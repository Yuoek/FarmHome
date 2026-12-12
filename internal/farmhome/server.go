package farmhome

import (
	"context"
	"crypto/tls"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

//go:embed static
var embeddedFiles embed.FS

const defaultBackendURL = "http://localhost:8090"

var farmHomeLocation = func() *time.Location {
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*60*60)
	}
	return location
}()

// Main starts the FarmHome HTTP service and blocks until it receives a shutdown signal.
func Main() {
	listenAddr := envOrDefault("CAMERA_LISTEN_ADDR", "0.0.0.0:8091")
	backendURL := envOrDefault("CAMERA_BACKEND_URL", defaultBackendURL)
	username := envOrDefault("CAMERA_USERNAME", "Yuoek")
	configuredPassword := strings.TrimSpace(os.Getenv("CAMERA_PASSWORD"))
	stateDir := envOrDefault("FARMHOME_STATE_DIR", "var")
	cameraDevicesFile := envOrDefault("CAMERA_DEVICES_FILE", filepath.Join(stateDir, "camera_devices.json"))
	inferenceNodesFile := envOrDefault("INFERENCE_NODES_FILE", filepath.Join(stateDir, "inference_nodes.json"))
	usersFile := envOrDefault("CAMERA_USERS_FILE", filepath.Join(stateDir, "users.json"))
	versionFile := envOrDefault("FARMHOME_VERSION_FILE", "data/version.md")
	newsFile := envOrDefault("FARMHOME_NEWS_FILE", "data/news.md")
	hugoAPIBaseURL := envOrDefault("FARMHOME_HUGO_API_BASE_URL", defaultHugoAPIBaseURL)
	versionAPIURL, err := hugoAPIEndpoint(hugoAPIBaseURL, "/api/farmhome/version/")
	if err != nil {
		log.Fatal(err)
	}
	newsAPIURL, err := hugoAPIEndpoint(hugoAPIBaseURL, "/api/farmhome/news/")
	if err != nil {
		log.Fatal(err)
	}
	sensorFile := envOrDefault("FARMHOME_SENSOR_FILE", defaultSensorFile)
	sensorSimulated := envBoolDefault("FARMHOME_SENSOR_SIMULATED", true)
	siteRuntimeFile := envOrDefault("FARMHOME_RUNTIME_FILE", filepath.Join(stateDir, "site_runtime.json"))
	auth := newAuthService(username, configuredPassword, "Yuoek123")
	if err := auth.loadUsersFile(usersFile); err != nil {
		log.Fatalf("加载用户账号失败: %v", err)
	}
	if auth.usingDefaultPassword(configuredPassword) {
		log.Printf("安全提示: 正在使用默认登录密码，请通过 CAMERA_PASSWORD 设置独立密码")
	}

	target, err := url.Parse(backendURL)
	if err != nil || target.Scheme == "" || target.Host == "" {
		log.Fatalf("检测服务地址无效 %q: %v", backendURL, err)
	}
	cameras, err := newCameraStore(backendURL, cameraDevicesFile)
	if err != nil {
		log.Fatalf("加载摄像头设备失败: %v", err)
	}
	npuNodeURL, npuNodeConfigured := os.LookupEnv("NPU_INFERENCE_URL")
	if !npuNodeConfigured {
		npuNodeURL = backendURL
		for _, camera := range cameras.list() {
			if camera.Mode == cameraModeROS {
				npuNodeURL = camera.URL
				break
			}
		}
	}
	gpuNodeURL := strings.TrimSpace(os.Getenv("GPU_INFERENCE_URL"))
	cpuNodeURL := strings.TrimSpace(os.Getenv("CPU_INFERENCE_URL"))
	inferenceNodes, err := newInferenceNodeStore(
		inferenceNodesFile,
		map[string]string{
			"cpu": cpuNodeURL,
			"npu": npuNodeURL,
			"gpu": gpuNodeURL,
		},
	)
	if err != nil {
		log.Fatalf("加载推理节点失败: %v", err)
	}
	siteRuntime, err := newSiteRuntimeStore(siteRuntimeFile, resolveInitialSiteStart(time.Now()))
	if err != nil {
		log.Fatalf("初始化网站运行计时失败: %v", err)
	}
	log.Printf("网站累计计时起点: %s", siteRuntime.startedAt().Format(time.RFC3339))

	proxy := newBackendProxy(target)
	staticRoot, err := fs.Sub(embeddedFiles, "static")
	if err != nil {
		log.Fatalf("加载静态资源失败: %v", err)
	}

	mux := http.NewServeMux()

	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		if _, authenticated := auth.sessionFromRequest(r); authenticated {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		serveEmbedded(staticRoot, "login.html", "text/html; charset=utf-8")(w, r)
	})
	// Release and news notices are public so they can also appear on the sign-in page.
	mux.HandleFunc("/api/version", versionHandler(versionFile, versionAPIURL))
	mux.HandleFunc("/api/news", newsHandler(newsFile, newsAPIURL))
	mux.HandleFunc("/api/site-runtime", siteRuntime.handle)
	mux.Handle("/api/sensors", auth.requireAPI(http.HandlerFunc(sensorHandler(sensorFile, sensorSimulated))))
	mux.HandleFunc("/api/auth/login", auth.handleLogin)
	mux.HandleFunc("/api/auth/register", auth.handleRegister)
	mux.Handle("/api/auth/me", auth.requireAPI(http.HandlerFunc(auth.handleMe)))
	mux.Handle("/api/auth/logout", auth.requireAPI(http.HandlerFunc(auth.handleLogout)))
	mux.Handle("/api/devices", auth.requireAPI(http.HandlerFunc(auth.handleDevices)))
	mux.Handle("/api/devices/", auth.requireAPI(http.HandlerFunc(auth.handleDeviceByID)))
	mux.Handle("/api/cameras", auth.requireAPI(http.HandlerFunc(cameras.handleCameras)))
	mux.Handle("/api/cameras/discover", auth.requireAPI(http.HandlerFunc(cameras.handleCameraDiscovery)))
	mux.Handle("/api/cameras/", auth.requireAPI(http.HandlerFunc(cameras.handleCameraRoute)))
	mux.Handle("/api/ros/discover", auth.requireAPI(http.HandlerFunc(cameras.handleRosDiscover)))
	mux.Handle(
		"/api/inference/nodes",
		auth.requireAPI(http.HandlerFunc(inferenceNodes.handleNodes)),
	)
	mux.Handle(
		"/api/inference/nodes/",
		auth.requireAPI(http.HandlerFunc(inferenceNodes.handleNode)),
	)
	mux.Handle(
		"/api/inference/detect/",
		auth.requireAPI(http.HandlerFunc(inferenceNodes.handleDetect)),
	)
	mux.Handle(
		"/api/inference/owners/",
		auth.requireAPI(http.HandlerFunc(inferenceNodes.handleOwner)),
	)
	mux.Handle(
		"/api/inference/discover",
		auth.requireAPI(http.HandlerFunc(inferenceNodes.handleDiscovery)),
	)
	// Video sources and inference nodes are independent. Never let the removed
	// camera-source binding path fall through to the detector proxy.
	mux.Handle(
		"/api/inference/source/",
		auth.requireAPI(http.NotFoundHandler()),
	)
	// /snap/ 单独预处理，捕获非法 % 转义
	mux.Handle("/snap/", auth.requireAPI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "%") {
			decoded, err := url.QueryUnescape(r.URL.Path)
			if err != nil {
				http.Error(w, "bad request: invalid percent escape", http.StatusBadRequest)
				return
			}
			r.URL.Path = decoded
		}
		proxy.ServeHTTP(w, r)
	})))
	mux.Handle("/stream", auth.requireAPI(proxy))
	mux.Handle("/api/", auth.requireAPI(proxy))

	mux.Handle("/assets/", cacheStatic(http.StripPrefix("/assets/", http.FileServer(http.FS(staticRoot)))))
	mux.HandleFunc("/favicon.svg", serveEmbedded(staticRoot, "favicon.svg", "image/svg+xml"))
	mux.HandleFunc("/sw.js", serveEmbedded(staticRoot, "sw.js", "application/javascript; charset=utf-8"))
	mux.Handle("/monitor", auth.requirePage(serveEmbedded(staticRoot, "monitor.html", "text/html; charset=utf-8")))
	mux.Handle("/monitor/", auth.requirePage(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/monitor", http.StatusMovedPermanently)
	})))
	mux.Handle("/devices", auth.requirePage(serveEmbedded(staticRoot, "devices.html", "text/html; charset=utf-8")))
	mux.Handle("/devices/", auth.requirePage(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/devices", http.StatusMovedPermanently)
	})))
	mux.HandleFunc("/healthz", healthHandler)
	mux.Handle("/", auth.requirePage(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		serveEmbedded(staticRoot, "index.html", "text/html; charset=utf-8")(w, r)
	})))

	appHandler := securityHeaders(sameOriginOnly(mux))
	publicHandler := appHandler
	var backendServer *http.Server
	var anubis *anubisSidecar

	if envBoolDefault("ANUBIS_ENABLED", true) {
		backendAddr := envOrDefault("ANUBIS_BACKEND_ADDR", "127.0.0.1:18091")
		backendListener, err := net.Listen("tcp", backendAddr)
		if err != nil {
			log.Fatalf("内置应用后端启动失败: %v", err)
		}
		backendServer = &http.Server{
			Addr:              backendAddr,
			Handler:           appHandler,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       2 * time.Minute,
			MaxHeaderBytes:    1 << 20,
		}
		go func() {
			if err := backendServer.Serve(backendListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("内置应用后端异常退出: %v", err)
			}
		}()

		anubisBind := envOrDefault("ANUBIS_BIND", "127.0.0.1:8923")
		autoStart := envBoolDefault("ANUBIS_AUTO_START", strings.TrimSpace(os.Getenv("ANUBIS_URL")) == "")
		if autoStart {
			anubis, err = startAnubisSidecar(anubisBackendTarget(backendListener))
			if err != nil {
				_ = backendListener.Close()
				log.Fatalf("Anubis 启动失败: %v", err)
			}
		}

		anubisURLText := strings.TrimSpace(os.Getenv("ANUBIS_URL"))
		var anubisURL *url.URL
		if anubisURLText != "" {
			anubisURL, err = url.Parse(anubisURLText)
			if err != nil || anubisURL.Scheme == "" || anubisURL.Host == "" {
				log.Fatalf("ANUBIS_URL 无效 %q: %v", anubisURLText, err)
			}
		} else {
			anubisURL, err = anubisURLForBind(anubisBind)
			if err != nil {
				log.Fatal(err)
			}
		}
		publicHandler = newAnubisFrontendProxy(
			anubisURL,
			envBoolDefault("ANUBIS_TRUST_PROXY_HEADERS", false),
		)
		log.Printf("Anubis 验证服务: %s", anubisURL.Redacted())
		log.Printf("应用内网后端: http://%s", backendListener.Addr())
	} else {
		log.Print("安全提示: ANUBIS_ENABLED=false，网站请求不会经过验证")
	}

	server := &http.Server{
		Addr:              listenAddr,
		Handler:           publicHandler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 20,
	}

	defer func() {
		if err := anubis.Stop(); err != nil {
			log.Printf("停止 Anubis 失败: %v", err)
		}
	}()

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
		<-stop

		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			log.Printf("服务关闭异常: %v", err)
		}
		if backendServer != nil {
			if err := backendServer.Shutdown(ctx); err != nil {
				log.Printf("内部服务关闭异常: %v", err)
			}
		}
	}()

	log.Printf("洛洛家网站已启动: http://%s", displayListenAddr(listenAddr))
	log.Printf("检测服务: %s", target)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("网站启动失败: %v", err)
	}
	<-shutdownDone
	log.Print("洛洛家网站已停止")
}

func newBackendProxy(target *url.URL) *httputil.ReverseProxy {
	return newReverseProxy(target, false)
}

func newCameraProxy(target *url.URL, camera cameraDevice, exactSource bool) *httputil.ReverseProxy {
	proxy := newReverseProxy(target, cameraSkipsTLSVerification(camera))
	if exactSource {
		proxy.Director = func(req *http.Request) {
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			req.URL.Path = target.Path
			req.URL.RawPath = target.RawPath
			req.URL.RawQuery = target.RawQuery
			req.Host = target.Host
			req.Header.Set("X-Forwarded-Host", req.Host)
			setCameraCredentials(req, camera)
		}
		return proxy
	}

	director := proxy.Director
	proxy.Director = func(req *http.Request) {
		director(req)
		setCameraCredentials(req, camera)
	}
	return proxy
}

func newCameraHTTPClient(camera cameraDevice) *http.Client {
	return &http.Client{
		Transport: newProxyTransport(cameraSkipsTLSVerification(camera)),
	}
}

func newReverseProxy(target *url.URL, skipTLSVerify bool) *httputil.ReverseProxy {
	transport := newProxyTransport(skipTLSVerify)
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = transport
	proxy.FlushInterval = -1
	originalDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		originalDirector(req)
		req.Host = target.Host
		if req.Header.Get("Accept") == "" && strings.HasPrefix(req.URL.Path, "/api/") {
			req.Header.Set("Accept", "application/json")
		}
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		log.Printf("连接上游服务失败 (%s): %v", r.URL.Path, err)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error":   "上游摄像头或检测服务暂时不可用",
			"detail":  err.Error(),
			"backend": target.Redacted(),
		})
	}
	return proxy
}

func newProxyTransport(skipTLSVerify bool) *http.Transport {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   8 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
	}
	if skipTLSVerify {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec
	}
	return transport
}

func setCameraCredentials(req *http.Request, camera cameraDevice) {
	if camera.Username != "" || camera.Password != "" {
		req.SetBasicAuth(camera.Username, camera.Password)
	}
}

func serveEmbedded(staticRoot fs.FS, name, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		data, err := fs.ReadFile(staticRoot, name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(data)
	}
}

func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Revalidate HTML-adjacent assets so a deploy cannot pair new markup
		// with an old translation dictionary or stylesheet.
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Permissions-Policy", "camera=(self), microphone=(), geolocation=()")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self' https://yuoek.icu; worker-src 'self'; frame-ancestors 'self'; base-uri 'self'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

func sameOriginOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost || r.Method == http.MethodPut ||
			r.Method == http.MethodPatch || r.Method == http.MethodDelete {
			origin := r.Header.Get("Origin")
			if origin != "" {
				parsed, err := url.Parse(origin)
				if err != nil || !strings.EqualFold(parsed.Host, r.Host) {
					writeJSONError(w, http.StatusForbidden, "跨站请求已被拒绝")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func healthHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":   true,
		"time": time.Now().Format(time.RFC3339),
	})
}

func envOrDefault(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func displayListenAddr(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return "127.0.0.1" + addr
	}
	if host, port, err := net.SplitHostPort(addr); err == nil && (host == "0.0.0.0" || host == "::") {
		return fmt.Sprintf("127.0.0.1:%s", port)
	}
	return addr
}
