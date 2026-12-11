package farmhome

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestAnubisURLForBind(t *testing.T) {
	tests := []struct {
		name string
		bind string
		want string
	}{
		{name: "loopback", bind: "127.0.0.1:8923", want: "http://127.0.0.1:8923"},
		{name: "wildcard ipv4", bind: "0.0.0.0:8923", want: "http://127.0.0.1:8923"},
		{name: "wildcard ipv6", bind: "[::]:8923", want: "http://127.0.0.1:8923"},
		{name: "ipv6 loopback", bind: "[::1]:8923", want: "http://[::1]:8923"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := anubisURLForBind(test.bind)
			if err != nil {
				t.Fatalf("anubisURLForBind(%q): %v", test.bind, err)
			}
			if got.String() != test.want {
				t.Fatalf("anubisURLForBind(%q) = %q, want %q", test.bind, got, test.want)
			}
		})
	}
}

func TestAnubisHealthcheckURL(t *testing.T) {
	got, err := anubisHealthcheckURL("127.0.0.1:9090")
	if err != nil {
		t.Fatal(err)
	}
	if got != "http://127.0.0.1:9090/healthz" {
		t.Fatalf("healthcheck URL = %q", got)
	}
}

func TestAnubisFrontendProxyPreservesPublicRequest(t *testing.T) {
	received := make(chan *http.Request, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- r.Clone(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()

	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := newAnubisFrontendProxy(target, false)

	request := httptest.NewRequest(http.MethodGet, "http://farmhome.test:8091/", nil)
	request.Host = "farmhome.test:8091"
	request.RemoteAddr = "192.0.2.10:4321"
	request.Header.Set(anubisClientIPHeader, "203.0.113.99")
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)

	if response.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusNoContent)
	}
	forwarded := <-received
	if forwarded.Host != "farmhome.test:8091" {
		t.Fatalf("upstream Host = %q, want public host", forwarded.Host)
	}
	if got := forwarded.Header.Get("X-Real-IP"); got != "192.0.2.10" {
		t.Fatalf("X-Real-IP = %q, want socket client address", got)
	}
	if got := forwarded.Header.Get(anubisClientIPHeader); got != "192.0.2.10" {
		t.Fatalf("%s = %q, want socket client address", anubisClientIPHeader, got)
	}
	if got := forwarded.Header.Get("X-Forwarded-Host"); got != "farmhome.test:8091" {
		t.Fatalf("X-Forwarded-Host = %q, want public host", got)
	}
}

func TestAnubisFrontendProxyUsesTrustedProxyIP(t *testing.T) {
	received := make(chan *http.Request, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- r.Clone(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))
	defer upstream.Close()

	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := newAnubisFrontendProxy(target, true)
	request := httptest.NewRequest(http.MethodGet, "http://farmhome.test/", nil)
	request.RemoteAddr = "10.0.0.2:4321"
	request.Header.Set("X-Real-IP", "198.51.100.24")
	response := httptest.NewRecorder()
	proxy.ServeHTTP(response, request)

	if response.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusNoContent)
	}
	if got := (<-received).Header.Get(anubisClientIPHeader); got != "198.51.100.24" {
		t.Fatalf("%s = %q, want trusted proxy client address", anubisClientIPHeader, got)
	}
}

func TestAnubisFrontendProxyReportsUnavailableVerifier(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	targetURL := (&url.URL{Scheme: "http", Host: listener.Addr().String()}).String()
	_ = listener.Close()
	target, err := url.Parse(targetURL)
	if err != nil {
		t.Fatal(err)
	}

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "http://farmhome.test/", nil)
	newAnubisFrontendProxy(target, false).ServeHTTP(response, request)

	if response.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusBadGateway)
	}
	body, err := io.ReadAll(response.Result().Body)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) == 0 {
		t.Fatal("expected a user-facing verification error")
	}
}
