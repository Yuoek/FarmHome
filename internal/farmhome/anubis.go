package farmhome

import (
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const anubisVersion = "v1.28.2"
const anubisClientIPHeader = "X-FarmHome-Client-IP"

type anubisSidecar struct {
	cmd  *exec.Cmd
	done chan error
}

func envBoolDefault(name string, fallback bool) bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	if value == "" {
		return fallback
	}
	return value == "1" || value == "true" || value == "yes" || value == "on"
}

func anubisURLForBind(bind string) (*url.URL, error) {
	host, port, err := net.SplitHostPort(strings.TrimSpace(bind))
	if err != nil || port == "" {
		return nil, fmt.Errorf("Anubis 监听地址 %q 无效: %w", bind, err)
	}
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		host = "127.0.0.1"
	}
	return &url.URL{Scheme: "http", Host: net.JoinHostPort(host, port)}, nil
}

func anubisHealthcheckURL(metricsBind string) (string, error) {
	target, err := anubisURLForBind(metricsBind)
	if err != nil {
		return "", err
	}
	target.Path = "/healthz"
	return target.String(), nil
}

func anubisBackendTarget(listener net.Listener) string {
	return (&url.URL{
		Scheme: "http",
		Host:   listener.Addr().String(),
	}).String()
}

func firstValidIP(values ...string) string {
	for _, value := range values {
		for _, candidate := range strings.Split(value, ",") {
			candidate = strings.Trim(strings.TrimSpace(candidate), `"`)
			if ip := net.ParseIP(candidate); ip != nil {
				return ip.String()
			}
		}
	}
	return ""
}

func anubisClientIP(r *http.Request, trustProxyHeaders bool) string {
	if trustProxyHeaders {
		if ip := firstValidIP(
			r.Header.Get("X-Real-IP"),
			r.Header.Get("X-Forwarded-For"),
		); ip != "" {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && net.ParseIP(host) != nil {
		return host
	}
	return firstValidIP(r.RemoteAddr)
}

func newAnubisFrontendProxy(target *url.URL, trustProxyHeaders bool) *httputil.ReverseProxy {
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = newProxyTransport(false)
	originalDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		originalHost := req.Host
		originalDirector(req)
		// Keep the public Host so Anubis builds the cookie and redirect for the
		// address the browser actually requested.
		req.Host = originalHost
		req.Header.Set("X-Forwarded-Host", originalHost)
		if req.Header.Get("X-Forwarded-Proto") == "" {
			if req.TLS == nil {
				req.Header.Set("X-Forwarded-Proto", "http")
			} else {
				req.Header.Set("X-Forwarded-Proto", "https")
			}
		}

		clientIP := anubisClientIP(req, trustProxyHeaders)
		req.Header.Del(anubisClientIPHeader)
		req.Header.Del("X-Real-IP")
		if clientIP != "" {
			req.Header.Set("X-Real-IP", clientIP)
			req.Header.Set(anubisClientIPHeader, clientIP)
		}
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		log.Printf("验证服务不可用 (%s): %v", r.URL.Path, err)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "访问验证服务暂时不可用，请稍后重试", http.StatusBadGateway)
	}
	return proxy
}

func locateAnubisBinary() (string, error) {
	if configured := strings.TrimSpace(os.Getenv("ANUBIS_BIN")); configured != "" {
		return configured, nil
	}
	arch := runtime.GOARCH
	if arch == "arm64" {
		arch = "arm64"
	} else if arch == "amd64" {
		arch = "amd64"
	}
	candidates := []string{
		filepath.Join("deploy", "anubis", "bin", "anubis"),
		filepath.Join("deploy", "anubis", ".cache", anubisVersion, arch, "anubis-1.28.2-linux-"+arch, "bin", "anubis"),
		filepath.Join("build", "anubis-native", "anubis-1.28.2-linux-"+arch, "bin", "anubis"),
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("未找到 Anubis 二进制；请设置 ANUBIS_BIN 或先运行 deploy/anubis/install-native.sh")
}

func startAnubisSidecar(target string) (*anubisSidecar, error) {
	binary, err := locateAnubisBinary()
	if err != nil {
		return nil, err
	}
	policy := strings.TrimSpace(os.Getenv("ANUBIS_POLICY_FILE"))
	if policy == "" {
		policy = filepath.Join("deploy", "anubis", "botPolicies.yaml")
	}
	if _, err := os.Stat(policy); err != nil {
		return nil, fmt.Errorf("Anubis 策略文件不可用: %w", err)
	}
	bind := envOrDefault("ANUBIS_BIND", "127.0.0.1:8923")
	metricsBind := envOrDefault("ANUBIS_METRICS_BIND", "127.0.0.1:9090")
	healthcheckURL, err := anubisHealthcheckURL(metricsBind)
	if err != nil {
		return nil, err
	}
	overrides := map[string]string{
		"BIND":                   bind,
		"TARGET":                 target,
		"POLICY_FNAME":           policy,
		"DIFFICULTY":             envOrDefault("ANUBIS_DIFFICULTY", "4"),
		"COOKIE_SECURE":          envOrDefault("ANUBIS_COOKIE_SECURE", "false"),
		"COOKIE_SAME_SITE":       envOrDefault("ANUBIS_COOKIE_SAME_SITE", "Lax"),
		"COOKIE_EXPIRATION_TIME": envOrDefault("ANUBIS_COOKIE_EXPIRATION_TIME", "168h"),
		"COOKIE_PARTITIONED":     envOrDefault("ANUBIS_COOKIE_PARTITIONED", "false"),
		"SERVE_ROBOTS_TXT":       "true",
		"METRICS_BIND":           metricsBind,
		"SLOG_LEVEL":             envOrDefault("ANUBIS_LOG_LEVEL", "INFO"),
		"USE_REMOTE_ADDRESS":     "false",
		"CUSTOM_REAL_IP_HEADER":  anubisClientIPHeader,
	}
	if redirectDomains := strings.TrimSpace(os.Getenv("ANUBIS_REDIRECT_DOMAINS")); redirectDomains != "" {
		overrides["REDIRECT_DOMAINS"] = redirectDomains
	}
	environment := os.Environ()
	for key, value := range overrides {
		environment = append(environment, key+"="+value)
	}
	if key := strings.TrimSpace(os.Getenv("ED25519_PRIVATE_KEY_HEX")); key != "" {
		environment = append(environment, "ED25519_PRIVATE_KEY_HEX="+key)
	}

	cmd := exec.Command(binary)
	cmd.Env = environment
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 Anubis 失败: %w", err)
	}
	sidecar := &anubisSidecar{cmd: cmd, done: make(chan error, 1)}
	go func() {
		sidecar.done <- cmd.Wait()
	}()

	healthClient := &http.Client{
		Timeout: 500 * time.Millisecond,
		Transport: &http.Transport{
			Proxy: nil,
		},
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-sidecar.done:
			if err == nil {
				err = errors.New("Anubis 提前退出")
			}
			return nil, err
		default:
		}
		response, err := healthClient.Get(healthcheckURL)
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return sidecar, nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	_ = sidecar.Stop()
	return nil, errors.New("Anubis 在 10 秒内未通过健康检查")
}

func (sidecar *anubisSidecar) Stop() error {
	if sidecar == nil || sidecar.cmd == nil || sidecar.cmd.Process == nil {
		return nil
	}
	_ = sidecar.cmd.Process.Signal(os.Interrupt)
	select {
	case err := <-sidecar.done:
		return err
	case <-time.After(5 * time.Second):
		return sidecar.cmd.Process.Kill()
	}
}
