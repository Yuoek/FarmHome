package farmhome

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoginSessionAndLogout(t *testing.T) {
	auth := newAuthService("admin", "correct-password", "")

	login := performLogin(t, auth, `{"username":"admin","password":"correct-password","device_id":"test-device","device_name":"Test browser"}`)
	if login.Code != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", login.Code, login.Body.String())
	}
	cookies := login.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != sessionCookieName || !cookies[0].HttpOnly {
		t.Fatalf("expected a secure HttpOnly session cookie, got %#v", cookies)
	}

	me := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	me.AddCookie(cookies[0])
	meResponse := httptest.NewRecorder()
	auth.handleMe(meResponse, me)
	if meResponse.Code != http.StatusOK {
		t.Fatalf("me status = %d, body = %s", meResponse.Code, meResponse.Body.String())
	}
	var meBody map[string]any
	if err := json.NewDecoder(meResponse.Body).Decode(&meBody); err != nil {
		t.Fatal(err)
	}
	if meBody["user"] != "admin" {
		t.Fatalf("unexpected user: %#v", meBody["user"])
	}

	logout := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	logout.AddCookie(cookies[0])
	logoutResponse := httptest.NewRecorder()
	auth.handleLogout(logoutResponse, logout)
	if logoutResponse.Code != http.StatusOK {
		t.Fatalf("logout status = %d", logoutResponse.Code)
	}

	expiredMe := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	expiredMe.AddCookie(cookies[0])
	expiredResponse := httptest.NewRecorder()
	auth.handleMe(expiredResponse, expiredMe)
	if expiredResponse.Code != http.StatusUnauthorized {
		t.Fatalf("me after logout status = %d", expiredResponse.Code)
	}
}

func TestRejectsWrongPassword(t *testing.T) {
	auth := newAuthService("admin", "correct-password", "")
	response := performLogin(t, auth, `{"username":"admin","password":"wrong"}`)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", response.Code)
	}
}

func TestMultipleDevicesAndRevoke(t *testing.T) {
	auth := newAuthService("admin", "correct-password", "")
	first := performLogin(t, auth, `{"username":"admin","password":"correct-password","device_id":"one","device_name":"Phone"}`)
	second := performLogin(t, auth, `{"username":"admin","password":"correct-password","device_id":"two","device_name":"Tablet"}`)
	firstCookie := first.Result().Cookies()[0]
	secondCookie := second.Result().Cookies()[0]

	listRequest := httptest.NewRequest(http.MethodGet, "/api/devices", nil)
	listRequest.AddCookie(firstCookie)
	listResponse := httptest.NewRecorder()
	auth.handleDevices(listResponse, listRequest)
	if listResponse.Code != http.StatusOK {
		t.Fatalf("devices status = %d, body = %s", listResponse.Code, listResponse.Body.String())
	}

	var body struct {
		Devices []map[string]any `json:"devices"`
		Total   int              `json:"total"`
	}
	if err := json.NewDecoder(listResponse.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Total != 2 || len(body.Devices) != 2 {
		t.Fatalf("expected 2 devices, got %#v", body)
	}

	var secondID string
	for _, device := range body.Devices {
		if device["device_name"] == "Tablet" {
			secondID, _ = device["id"].(string)
		}
	}
	if secondID == "" {
		t.Fatal("tablet device was not listed")
	}

	revoke := httptest.NewRequest(http.MethodDelete, "/api/devices/"+secondID, nil)
	revoke.AddCookie(firstCookie)
	revokeResponse := httptest.NewRecorder()
	auth.handleDeviceByID(revokeResponse, revoke)
	if revokeResponse.Code != http.StatusOK {
		t.Fatalf("revoke status = %d, body = %s", revokeResponse.Code, revokeResponse.Body.String())
	}

	secondMe := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	secondMe.AddCookie(secondCookie)
	secondMeResponse := httptest.NewRecorder()
	auth.handleMe(secondMeResponse, secondMe)
	if secondMeResponse.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session status = %d, want 401", secondMeResponse.Code)
	}
}

func TestLoginRateLimit(t *testing.T) {
	auth := newAuthService("admin", "correct-password", "")
	for i := 0; i < 5; i++ {
		response := performLogin(t, auth, `{"username":"admin","password":"wrong"}`)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d status = %d", i+1, response.Code)
		}
	}
	blocked := performLogin(t, auth, `{"username":"admin","password":"correct-password"}`)
	if blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("blocked status = %d, want 429", blocked.Code)
	}
}

func TestRegistrationCreatesPersistentAccountAndSession(t *testing.T) {
	usersFile := filepath.Join(t.TempDir(), "users.json")
	auth := newAuthService("admin", "correct-password", "")
	if err := auth.loadUsersFile(usersFile); err != nil {
		t.Fatal(err)
	}

	register := httptest.NewRequest(
		http.MethodPost,
		"/api/auth/register",
		strings.NewReader(`{"username":"farmer","password":"long-password","device_name":"Test phone"}`),
	)
	register.Header.Set("Content-Type", "application/json")
	register.RemoteAddr = "192.0.2.20:43210"
	response := httptest.NewRecorder()
	auth.handleRegister(response, register)
	if response.Code != http.StatusCreated {
		t.Fatalf("register status = %d, body = %s", response.Code, response.Body.String())
	}
	cookies := response.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != sessionCookieName {
		t.Fatalf("registration did not create a session cookie: %#v", cookies)
	}

	reloaded := newAuthService("admin", "correct-password", "")
	if err := reloaded.loadUsersFile(usersFile); err != nil {
		t.Fatal(err)
	}
	login := performLogin(
		t,
		reloaded,
		`{"username":"farmer","password":"long-password","device_name":"Reloaded phone"}`,
	)
	if login.Code != http.StatusOK {
		t.Fatalf("reloaded account login status = %d, body = %s", login.Code, login.Body.String())
	}
}

func TestRegistrationRejectsDuplicateAndWeakCredentials(t *testing.T) {
	auth := newAuthService("admin", "correct-password", "")
	duplicate := httptest.NewRequest(
		http.MethodPost,
		"/api/auth/register",
		strings.NewReader(`{"username":"admin","password":"another-password"}`),
	)
	duplicate.Header.Set("Content-Type", "application/json")
	duplicateResponse := httptest.NewRecorder()
	auth.handleRegister(duplicateResponse, duplicate)
	if duplicateResponse.Code != http.StatusConflict {
		t.Fatalf("duplicate username status = %d, want 409", duplicateResponse.Code)
	}

	weak := httptest.NewRequest(
		http.MethodPost,
		"/api/auth/register",
		strings.NewReader(`{"username":"farmer","password":"short"}`),
	)
	weak.Header.Set("Content-Type", "application/json")
	weakResponse := httptest.NewRecorder()
	auth.handleRegister(weakResponse, weak)
	if weakResponse.Code != http.StatusBadRequest {
		t.Fatalf("weak password status = %d, want 400", weakResponse.Code)
	}
}

func TestRequirePageRedirectsToLogin(t *testing.T) {
	auth := newAuthService("admin", "correct-password", "")
	handler := auth.requirePage(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodGet, "/monitor?view=wide", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", response.Code)
	}
	if location := response.Header().Get("Location"); !strings.Contains(location, "next=%2Fmonitor%3Fview%3Dwide") {
		t.Fatalf("unexpected redirect location %q", location)
	}
}

func TestExpiredSessionIsRejected(t *testing.T) {
	auth := newAuthService("admin", "correct-password", "")
	now := time.Now()
	auth.now = func() time.Time { return now }
	login := performLogin(t, auth, `{"username":"admin","password":"correct-password"}`)
	cookie := login.Result().Cookies()[0]

	auth.now = func() time.Time { return now.Add(auth.ttl + time.Second) }
	request := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	auth.handleMe(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("expired session status = %d, want 401", response.Code)
	}
}

func performLogin(t *testing.T, auth *authService, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = "192.0.2.10:43210"
	response := httptest.NewRecorder()
	auth.handleLogin(response, request)
	return response
}
