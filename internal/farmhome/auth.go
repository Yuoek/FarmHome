package farmhome

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	sessionCookieName = "farm_session"
	defaultSessionTTL = 30 * 24 * time.Hour
	maxLoginBodySize  = 16 << 10
)

type authService struct {
	username string
	password string
	ttl      time.Duration
	now      func() time.Time

	mu        sync.Mutex
	users     map[string]userAccount
	usersFile string
	sessions  map[string]*deviceSession
	attempts  map[string]*loginAttempt
}

type userAccount struct {
	Username   string
	Salt       []byte
	Hash       []byte
	Iterations int
	CreatedAt  time.Time
	Managed    bool
}

type deviceSession struct {
	ID         string    `json:"id"`
	User       string    `json:"user"`
	DeviceID   string    `json:"device_id"`
	DeviceName string    `json:"device_name"`
	IP         string    `json:"ip"`
	UserAgent  string    `json:"-"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"-"`
}

type loginAttempt struct {
	Count       int
	WindowStart time.Time
	BlockedTill time.Time
}

type credentials struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	DeviceID   string `json:"device_id"`
	DeviceName string `json:"device_name"`
}

func newAuthService(username, password, defaultPassword string) *authService {
	service := &authService{
		username: username,
		password: password,
		ttl:      defaultSessionTTL,
		now:      time.Now,
		users:    make(map[string]userAccount),
		sessions: make(map[string]*deviceSession),
		attempts: make(map[string]*loginAttempt),
	}
	if username == "" {
		service.username = "admin"
	}
	if password == "" {
		service.password = defaultPassword
	}
	account, err := newPasswordAccount(service.username, service.password, true)
	if err == nil {
		service.users[service.username] = account
	}
	return service
}

func (a *authService) usingDefaultPassword(configured string) bool {
	return strings.TrimSpace(configured) == ""
}

func (a *authService) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if !isJSONRequest(r) {
		writeJSONError(w, http.StatusUnsupportedMediaType, "请求格式必须为 JSON")
		return
	}

	clientKey := requestClientKey(r)
	if retryAfter := a.loginBlockedFor(clientKey); retryAfter > 0 {
		w.Header().Set("Retry-After", retryAfterSeconds(retryAfter))
		writeJSONError(w, http.StatusTooManyRequests, "登录尝试过于频繁，请稍后再试")
		return
	}

	var body credentials
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxLoginBodySize))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "登录信息格式不正确")
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if body.Username == "" || body.Password == "" {
		writeJSONError(w, http.StatusBadRequest, "请输入用户名和密码")
		return
	}

	if !a.authenticate(body.Username, body.Password) {
		a.recordLoginFailure(clientKey)
		writeJSONError(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	a.clearLoginFailures(clientKey)
	a.createSession(w, r, body)
}

func (a *authService) createSession(
	w http.ResponseWriter,
	r *http.Request,
	body credentials,
) {
	token, err := randomToken()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "无法创建登录会话")
		return
	}
	now := a.now().UTC()
	device := &deviceSession{
		ID:         randomID(),
		User:       body.Username,
		DeviceID:   cleanDeviceID(body.DeviceID),
		DeviceName: cleanDeviceName(body.DeviceName, r.UserAgent()),
		IP:         requestClientIP(r),
		UserAgent:  truncate(strings.TrimSpace(r.UserAgent()), 300),
		CreatedAt:  now,
		LastSeenAt: now,
		ExpiresAt:  now.Add(a.ttl),
	}

	a.mu.Lock()
	a.pruneLocked(now)
	a.sessions[tokenDigest(token)] = device
	a.mu.Unlock()

	http.SetCookie(w, a.sessionCookie(r, token, int(a.ttl.Seconds())))
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          body.Username,
		"device":        device,
	})
}

func (a *authService) handleMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	current, ok := a.sessionFromRequest(r)
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "尚未登录")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          current.User,
		"device":        current,
	})
}

func (a *authService) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		a.mu.Lock()
		delete(a.sessions, tokenDigest(cookie.Value))
		a.mu.Unlock()
	}
	http.SetCookie(w, a.sessionCookie(r, "", -1))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *authService) handleDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	current, ok := a.sessionFromRequest(r)
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "尚未登录")
		return
	}

	now := a.now()
	a.mu.Lock()
	a.pruneLocked(now)
	devices := make([]map[string]any, 0, len(a.sessions))
	for _, session := range a.sessions {
		if session.User != current.User {
			continue
		}
		devices = append(devices, map[string]any{
			"id":               session.ID,
			"device_name":      session.DeviceName,
			"device_id":        session.DeviceID,
			"ip":               session.IP,
			"created_at":       session.CreatedAt,
			"last_seen_at":     session.LastSeenAt,
			"current":          session.ID == current.ID,
			"expires_in_hours": int(session.ExpiresAt.Sub(now).Hours()),
		})
	}
	a.mu.Unlock()

	for i := 1; i < len(devices); i++ {
		for j := i; j > 0 && timeValue(devices[j]["last_seen_at"]).After(timeValue(devices[j-1]["last_seen_at"])); j-- {
			devices[j], devices[j-1] = devices[j-1], devices[j]
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"devices": devices,
		"total":   len(devices),
	})
}

func (a *authService) handleDeviceByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		methodNotAllowed(w, http.MethodDelete)
		return
	}
	current, ok := a.sessionFromRequest(r)
	if !ok {
		writeJSONError(w, http.StatusUnauthorized, "尚未登录")
		return
	}
	deviceID := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/devices/"))
	if deviceID == "" || strings.Contains(deviceID, "/") {
		writeJSONError(w, http.StatusNotFound, "设备不存在")
		return
	}

	removed := false
	removedCurrent := false
	a.mu.Lock()
	for tokenHash, session := range a.sessions {
		if session.User == current.User && session.ID == deviceID {
			delete(a.sessions, tokenHash)
			removed = true
			removedCurrent = session.ID == current.ID
			break
		}
	}
	a.mu.Unlock()
	if !removed {
		writeJSONError(w, http.StatusNotFound, "设备不存在或已退出")
		return
	}
	if removedCurrent {
		http.SetCookie(w, a.sessionCookie(r, "", -1))
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "current": removedCurrent})
}

func (a *authService) requirePage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := a.sessionFromRequest(r); !ok {
			nextURL := "/login"
			if r.URL.RequestURI() != "/" {
				nextURL += "?next=" + urlQueryEscape(r.URL.RequestURI())
			}
			http.Redirect(w, r, nextURL, http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *authService) requireAPI(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := a.sessionFromRequest(r); !ok {
			writeJSONError(w, http.StatusUnauthorized, "登录已失效，请重新登录")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *authService) sessionFromRequest(r *http.Request) (deviceSession, bool) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return deviceSession{}, false
	}
	now := a.now()
	digest := tokenDigest(cookie.Value)

	a.mu.Lock()
	defer a.mu.Unlock()
	session, ok := a.sessions[digest]
	if !ok || !session.ExpiresAt.After(now) {
		delete(a.sessions, digest)
		return deviceSession{}, false
	}
	session.LastSeenAt = now
	return cloneSession(session), true
}

func (a *authService) pruneLocked(now time.Time) {
	for tokenHash, session := range a.sessions {
		if !session.ExpiresAt.After(now) {
			delete(a.sessions, tokenHash)
		}
	}
	for key, attempt := range a.attempts {
		if now.After(attempt.BlockedTill) && now.Sub(attempt.WindowStart) > 10*time.Minute {
			delete(a.attempts, key)
		}
	}
}

func (a *authService) loginBlockedFor(key string) time.Duration {
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	attempt := a.attempts[key]
	if attempt == nil || !attempt.BlockedTill.After(now) {
		return 0
	}
	return attempt.BlockedTill.Sub(now)
}

func (a *authService) recordLoginFailure(key string) {
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	attempt := a.attempts[key]
	if attempt == nil || now.Sub(attempt.WindowStart) > 10*time.Minute {
		attempt = &loginAttempt{WindowStart: now}
		a.attempts[key] = attempt
	}
	attempt.Count++
	if attempt.Count >= 5 {
		attempt.BlockedTill = now.Add(5 * time.Minute)
		attempt.Count = 0
		attempt.WindowStart = now
	}
}

func (a *authService) clearLoginFailures(key string) {
	a.mu.Lock()
	delete(a.attempts, key)
	a.mu.Unlock()
}

func (a *authService) sessionCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	return &http.Cookie{
		Name:     sessionCookieName,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
	}
}

func cloneSession(session *deviceSession) deviceSession {
	return *session
}

func cleanDeviceID(value string) string {
	value = truncate(strings.TrimSpace(value), 80)
	if value == "" {
		return randomID()
	}
	return value
}

func cleanDeviceName(value, userAgent string) string {
	value = strings.TrimSpace(value)
	if value != "" {
		return truncate(value, 80)
	}
	lower := strings.ToLower(userAgent)
	switch {
	case strings.Contains(lower, "iphone"):
		return "iPhone"
	case strings.Contains(lower, "ipad"):
		return "iPad"
	case strings.Contains(lower, "android"):
		return "Android 设备"
	case strings.Contains(lower, "windows"):
		return "Windows 设备"
	case strings.Contains(lower, "macintosh") || strings.Contains(lower, "mac os"):
		return "Mac 设备"
	case strings.Contains(lower, "linux"):
		return "Linux 设备"
	default:
		return "浏览器设备"
	}
}

func requestClientKey(r *http.Request) string {
	return requestClientIP(r)
}

func requestClientIP(r *http.Request) string {
	remote := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(remote); err == nil {
		return host
	}
	if remote == "" {
		return "unknown"
	}
	return remote
}

func constantTimeEqual(left, right string) bool {
	leftHash := sha256.Sum256([]byte(left))
	rightHash := sha256.Sum256([]byte(right))
	return subtle.ConstantTimeCompare(leftHash[:], rightHash[:]) == 1
}

func tokenDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func randomToken() (string, error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

func randomID() string {
	value, err := randomToken()
	if err != nil {
		return time.Now().UTC().Format("20060102150405.000000000")
	}
	return value[:16]
}

func truncate(value string, max int) string {
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max])
}

func isJSONRequest(r *http.Request) bool {
	return strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json")
}

func methodNotAllowed(w http.ResponseWriter, allowed string) {
	w.Header().Set("Allow", allowed)
	writeJSONError(w, http.StatusMethodNotAllowed, "请求方法不被允许")
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{
		"error":  message,
		"status": status,
	})
}

func retryAfterSeconds(duration time.Duration) string {
	seconds := int(duration.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	return strconv.Itoa(seconds)
}

func timeValue(value any) time.Time {
	switch typed := value.(type) {
	case time.Time:
		return typed
	case string:
		parsed, _ := time.Parse(time.RFC3339Nano, typed)
		return parsed
	default:
		return time.Time{}
	}
}

func urlQueryEscape(value string) string {
	return url.QueryEscape(value)
}
