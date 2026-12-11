package farmhome

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxCameraBodySize  = 32 << 10
	cameraFileVersion  = 1
	cameraModeAuto     = "auto"
	cameraModeDetector = "detector"
	cameraModeMJPEG    = "mjpeg"
	cameraModeROS      = "ros"
	defaultROSTopic    = "/image_raw"
	maxROSResponseSize = 1 << 20
)

var (
	errCameraNotFound = errors.New("摄像头不存在")
	errCameraExists   = errors.New("该地址的摄像头已添加")
)

type cameraDevice struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	URL         string    `json:"url"`
	Host        string    `json:"host"`
	Port        int       `json:"port"`
	Mode        string    `json:"mode"`
	ROSTopic    string    `json:"ros_topic,omitempty"`
	Username    string    `json:"username,omitempty"`
	Password    string    `json:"password,omitempty"`
	InsecureTLS bool      `json:"insecure_tls,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type cameraView struct {
	cameraDevice
	HasCredentials bool `json:"has_credentials"`
}

type cameraFile struct {
	Version int            `json:"version"`
	Cameras []cameraDevice `json:"cameras"`
}

type cameraInput struct {
	Name        string `json:"name"`
	Address     string `json:"address"`
	URL         string `json:"url"`
	Port        any    `json:"port"`
	Mode        string `json:"mode"`
	ROSTopic    string `json:"ros_topic"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	InsecureTLS bool   `json:"insecure_tls"`
}

type cameraStore struct {
	mu            sync.RWMutex
	cameras       map[string]cameraDevice
	path          string
	persistMu     sync.Mutex
	probeMu       sync.Mutex
	probeCache    map[string]cameraProbe
	alertOnce     sync.Once
	browserAlerts *browserAlertStore
}

type cameraProbe struct {
	CheckedAt time.Time
	Online    bool
	Detail    string
}

type rosTopicInfo struct {
	Name       string   `json:"name"`
	Type       string   `json:"type"`
	Publishers []string `json:"publishers,omitempty"`
	Nodes      []string `json:"nodes,omitempty"`
	Available  bool     `json:"available"`
	Ambiguous  bool     `json:"ambiguous,omitempty"`
}

type rosTopicsPayload struct {
	Source       string         `json:"source"`
	CurrentTopic string         `json:"current_topic"`
	Topics       []rosTopicInfo `json:"topics"`
	Detail       string         `json:"detail,omitempty"`
}

func newCameraStore(seedURL, path string) (*cameraStore, error) {
	store := &cameraStore{
		cameras:    make(map[string]cameraDevice),
		path:       strings.TrimSpace(path),
		probeCache: make(map[string]cameraProbe),
	}

	if store.path != "" {
		err := store.load()
		if err == nil {
			return store, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}

	normalized, host, port, err := normalizeCameraURL(seedURL, "")
	if err != nil {
		return nil, fmt.Errorf("默认摄像头地址无效: %w", err)
	}
	now := time.Now().UTC()
	store.cameras["default"] = cameraDevice{
		ID:        "default",
		Name:      envOrDefault("CAMERA_DEVICE_NAME", "1 号农棚"),
		URL:       normalized,
		Host:      host,
		Port:      port,
		Mode:      inferCameraMode(normalized, ""),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := store.save(); err != nil {
		return nil, fmt.Errorf("保存摄像头设备失败: %w", err)
	}
	return store, nil
}

func (s *cameraStore) load() error {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	var stored cameraFile
	if err := json.Unmarshal(data, &stored); err != nil {
		return fmt.Errorf("读取摄像头设备文件失败: %w", err)
	}
	if stored.Version != cameraFileVersion {
		return fmt.Errorf("不支持的摄像头设备文件版本: %d", stored.Version)
	}
	for _, camera := range stored.Cameras {
		normalized, host, port, err := normalizeCameraURL(camera.URL, "")
		if err != nil {
			return fmt.Errorf("摄像头 %q 的地址无效: %w", camera.Name, err)
		}
		camera.URL = normalized
		camera.Host = host
		camera.Port = port
		if camera.Mode == "" || camera.Mode == cameraModeAuto {
			camera.Mode = inferCameraMode(camera.URL, "")
		}
		if camera.Mode == cameraModeROS {
			topic, topicErr := normalizeROSTopic(camera.ROSTopic)
			if topicErr != nil {
				return fmt.Errorf("ROS 设备 %q 的话题无效: %w", camera.Name, topicErr)
			}
			camera.ROSTopic = topic
		} else {
			camera.ROSTopic = ""
		}
		if camera.ID == "" {
			camera.ID = randomID()
		}
		if camera.Name == "" {
			camera.Name = defaultCameraName(host)
		}
		s.cameras[camera.ID] = camera
	}
	return nil
}

func (s *cameraStore) save() error {
	if s.path == "" {
		return nil
	}

	s.mu.RLock()
	cameras := make([]cameraDevice, 0, len(s.cameras))
	for _, camera := range s.cameras {
		cameras = append(cameras, camera)
	}
	s.mu.RUnlock()
	return s.writeCameras(cameras)
}

func (s *cameraStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	cameras := make([]cameraDevice, 0, len(s.cameras))
	for _, camera := range s.cameras {
		cameras = append(cameras, camera)
	}
	return s.writeCameras(cameras)
}

func (s *cameraStore) writeCameras(cameras []cameraDevice) error {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	sort.Slice(cameras, func(i, j int) bool {
		return cameras[i].CreatedAt.Before(cameras[j].CreatedAt)
	})
	data, err := json.MarshalIndent(cameraFile{
		Version: cameraFileVersion,
		Cameras: cameras,
	}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".camera-devices-*.tmp")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)

	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempName, s.path)
}

func (s *cameraStore) list() []cameraDevice {
	s.mu.RLock()
	defer s.mu.RUnlock()

	cameras := make([]cameraDevice, 0, len(s.cameras))
	for _, camera := range s.cameras {
		cameras = append(cameras, camera)
	}
	sort.Slice(cameras, func(i, j int) bool {
		if cameras[i].CreatedAt.Equal(cameras[j].CreatedAt) {
			return cameras[i].Name < cameras[j].Name
		}
		return cameras[i].CreatedAt.Before(cameras[j].CreatedAt)
	})
	return cameras
}

func (s *cameraStore) get(id string) (cameraDevice, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	camera, ok := s.cameras[id]
	return camera, ok
}

func (s *cameraStore) add(input cameraInput) (cameraDevice, error) {
	rawAddress := strings.TrimSpace(input.Address)
	if rawAddress == "" {
		rawAddress = strings.TrimSpace(input.URL)
	}
	portValue, err := cameraPortArgument(input.Port)
	if err != nil {
		return cameraDevice{}, err
	}
	normalized, host, port, err := normalizeCameraURL(rawAddress, portValue)
	if err != nil {
		return cameraDevice{}, err
	}
	mode, err := normalizeCameraMode(input.Mode, normalized)
	if err != nil {
		return cameraDevice{}, err
	}
	rosTopic := ""
	if mode == cameraModeROS {
		rosTopic = strings.TrimSpace(input.ROSTopic)
		if rosTopic == "" {
			topics, fetchErr := fetchROSTopics(cameraDevice{
				URL:         normalized,
				Host:        host,
				Port:        port,
				Mode:        cameraModeROS,
				Username:    truncate(strings.TrimSpace(input.Username), 120),
				Password:    input.Password,
				InsecureTLS: input.InsecureTLS,
			})
			if fetchErr != nil {
				return cameraDevice{}, fmt.Errorf("自动分配 ROS 节点失败: %w", fetchErr)
			}
			rosTopic, err = preferredROSTopic(topics)
			if err != nil {
				return cameraDevice{}, err
			}
		} else {
			rosTopic, err = normalizeROSTopic(rosTopic)
			if err != nil {
				return cameraDevice{}, err
			}
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.cameras {
		sameSource := existing.Mode != cameraModeROS &&
			mode != cameraModeROS &&
			strings.EqualFold(existing.URL, normalized)
		sameROSTopic := existing.Mode == cameraModeROS &&
			mode == cameraModeROS &&
			strings.EqualFold(existing.URL, normalized) &&
			existing.ROSTopic == rosTopic
		if sameSource || sameROSTopic {
			return cameraDevice{}, errCameraExists
		}
	}

	now := time.Now().UTC()
	id := randomID()
	for s.cameras[id].ID != "" {
		id = randomID()
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = defaultCameraName(host)
	}
	name = truncate(name, 60)
	camera := cameraDevice{
		ID:          id,
		Name:        name,
		URL:         normalized,
		Host:        host,
		Port:        port,
		Mode:        mode,
		ROSTopic:    rosTopic,
		Username:    truncate(strings.TrimSpace(input.Username), 120),
		Password:    input.Password,
		InsecureTLS: input.InsecureTLS,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	s.cameras[id] = camera
	if err := s.saveLocked(); err != nil {
		delete(s.cameras, id)
		return cameraDevice{}, err
	}
	return camera, nil
}

func (s *cameraStore) delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	camera, ok := s.cameras[id]
	if !ok {
		return errCameraNotFound
	}
	delete(s.cameras, id)
	if err := s.saveLocked(); err != nil {
		s.cameras[id] = camera
		return err
	}
	return nil
}

func (camera cameraDevice) publicView() cameraView {
	view := cameraView{
		cameraDevice:   camera,
		HasCredentials: camera.Username != "" || camera.Password != "",
	}
	view.Username = ""
	view.Password = ""
	return view
}

func (s *cameraStore) setROSTopic(id, topic string) (cameraDevice, error) {
	normalized, err := normalizeROSTopic(topic)
	if err != nil {
		return cameraDevice{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	camera, ok := s.cameras[id]
	if !ok {
		return cameraDevice{}, errCameraNotFound
	}
	if camera.Mode != cameraModeROS {
		return cameraDevice{}, errors.New("该设备不是 ROS 视频来源")
	}
	previous := camera.ROSTopic
	camera.ROSTopic = normalized
	camera.UpdatedAt = time.Now().UTC()
	s.cameras[id] = camera
	if err := s.saveLocked(); err != nil {
		camera.ROSTopic = previous
		s.cameras[id] = camera
		return cameraDevice{}, err
	}
	return camera, nil
}

func (s *cameraStore) handleCameras(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		stored := s.list()
		cameras := make([]cameraView, 0, len(stored))
		for _, camera := range stored {
			cameras = append(cameras, camera.publicView())
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"cameras": cameras,
			"total":   len(cameras),
		})
	case http.MethodPost:
		if !isJSONRequest(r) {
			writeJSONError(w, http.StatusUnsupportedMediaType, "请求格式必须为 JSON")
			return
		}
		var input cameraInput
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCameraBodySize))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			writeJSONError(w, http.StatusBadRequest, "设备信息格式不正确")
			return
		}
		if err := ensureSingleJSONValue(decoder); err != nil {
			writeJSONError(w, http.StatusBadRequest, "设备信息格式不正确")
			return
		}
		camera, err := s.add(input)
		if err != nil {
			switch {
			case errors.Is(err, errCameraExists):
				writeJSONError(w, http.StatusConflict, err.Error())
			case strings.Contains(err.Error(), "地址") ||
				strings.Contains(err.Error(), "端口") ||
				strings.Contains(err.Error(), "主机") ||
				strings.Contains(err.Error(), "模式"):
				writeJSONError(w, http.StatusBadRequest, err.Error())
			default:
				writeJSONError(w, http.StatusInternalServerError, "保存摄像头设备失败")
			}
			return
		}
		if camera.Mode == cameraModeROS {
			if err := switchROSTopic(camera, camera.ROSTopic); err != nil {
				_ = s.delete(camera.ID)
				writeJSONError(w, http.StatusBadGateway, "ROS 话题接入失败: "+err.Error())
				return
			}
		}
		w.Header().Set("Location", "/api/cameras/"+url.PathEscape(camera.ID))
		writeJSON(w, http.StatusCreated, camera.publicView())
	default:
		methodNotAllowed(w, http.MethodGet+", "+http.MethodPost)
	}
}

func (s *cameraStore) handleRosDiscover(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if !isJSONRequest(r) {
		writeJSONError(w, http.StatusUnsupportedMediaType, "请求格式必须为 JSON")
		return
	}
	var input cameraInput
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCameraBodySize))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || ensureSingleJSONValue(decoder) != nil {
		writeJSONError(w, http.StatusBadRequest, "ROS 服务信息格式不正确")
		return
	}
	camera, err := rosCameraFromInput(input)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	topics, err := fetchROSTopics(camera)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "无法从 ROS 检测服务获取话题: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, topics)
}

func (s *cameraStore) handleROSCameraTopics(
	w http.ResponseWriter,
	r *http.Request,
	camera cameraDevice,
) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	topics, err := fetchROSTopics(camera)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "无法从 ROS 检测服务获取话题: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, topics)
}

func (s *cameraStore) handleROSCameraTopic(
	w http.ResponseWriter,
	r *http.Request,
	id string,
	camera cameraDevice,
) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if !isJSONRequest(r) {
		writeJSONError(w, http.StatusUnsupportedMediaType, "请求格式必须为 JSON")
		return
	}
	var payload struct {
		Topic string `json:"topic"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCameraBodySize))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil || ensureSingleJSONValue(decoder) != nil {
		writeJSONError(w, http.StatusBadRequest, "ROS 话题格式不正确")
		return
	}
	topic, err := normalizeROSTopic(payload.Topic)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := switchROSTopic(camera, topic); err != nil {
		writeJSONError(w, http.StatusBadGateway, "ROS 话题切换失败: "+err.Error())
		return
	}
	updated, err := s.setROSTopic(id, topic)
	if errors.Is(err, errCameraNotFound) {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "保存 ROS 话题失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated.publicView())
}

func (s *cameraStore) handleCameraRoute(w http.ResponseWriter, r *http.Request) {
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/cameras/"), "/")
	if rest == "" {
		writeJSONError(w, http.StatusNotFound, "摄像头不存在")
		return
	}
	parts := strings.Split(rest, "/")
	id := parts[0]
	camera, ok := s.get(id)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "摄像头不存在")
		return
	}

	if len(parts) >= 2 {
		action := parts[1]
		if action == "alert" {
			s.handleBrowserAlert(w, r, camera)
			return
		}
		if action == "logs" &&
			(camera.Mode == cameraModeMJPEG || camera.Mode == cameraModeROS) {
			if r.Method != http.MethodGet {
				methodNotAllowed(w, http.MethodGet)
				return
			}
			s.writeBrowserAlerts(w, camera)
			return
		}
		if action == "snap" && len(parts) >= 3 && parts[2] == "browser" {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				methodNotAllowed(w, http.MethodGet+", "+http.MethodHead)
				return
			}
			if s.serveBrowserAlertSnapshot(w, strings.Join(parts[2:], "/")) {
				return
			}
			writeJSONError(w, http.StatusNotFound, "告警截图不存在")
			return
		}
	}

	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, camera.publicView())
		case http.MethodDelete:
			err := s.delete(id)
			if errors.Is(err, errCameraNotFound) {
				writeJSONError(w, http.StatusNotFound, err.Error())
				return
			}
			if err != nil {
				writeJSONError(w, http.StatusInternalServerError, "删除摄像头设备失败")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
		default:
			methodNotAllowed(w, http.MethodGet+", "+http.MethodDelete)
		}
		return
	}

	action := parts[1]
	if camera.Mode == cameraModeROS {
		switch action {
		case "ros-topics":
			s.handleROSCameraTopics(w, r, camera)
			return
		case "ros-topic":
			s.handleROSCameraTopic(w, r, id, camera)
			return
		}
	}
	if camera.Mode == cameraModeMJPEG {
		s.handleMJPEGCameraRoute(w, r, camera, action, parts)
		return
	}
	proxyPath := ""
	switch action {
	case "status":
		proxyPath = "/api/status"
	case "logs":
		proxyPath = "/api/logs"
	case "settings":
		proxyPath = "/api/settings"
	case "stream":
		proxyPath = "/stream"
	case "raw":
		proxyPath = "/raw"
	case "snap":
		if len(parts) < 3 {
			writeJSONError(w, http.StatusNotFound, "截图不存在")
			return
		}
		filename := strings.Join(parts[2:], "/")
		if filename == "" || strings.Contains(filename, "..") || strings.ContainsRune(filename, '\\') {
			writeJSONError(w, http.StatusNotFound, "截图不存在")
			return
		}
		proxyPath = "/snap/" + filename
	case "api":
		if len(parts) < 3 {
			writeJSONError(w, http.StatusNotFound, "接口不存在")
			return
		}
		switch parts[2] {
		case "status":
			proxyPath = "/api/status"
		case "logs":
			proxyPath = "/api/logs"
		case "settings":
			proxyPath = "/api/settings"
		default:
			writeJSONError(w, http.StatusNotFound, "接口不存在")
			return
		}
	default:
		writeJSONError(w, http.StatusNotFound, "接口不存在")
		return
	}

	if action == "stream" || action == "raw" || action == "snap" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			methodNotAllowed(w, http.MethodGet+", "+http.MethodHead)
			return
		}
	}
	if action == "settings" && r.Method != http.MethodGet && r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodGet+", "+http.MethodPost)
		return
	}
	if action != "settings" && action != "stream" && action != "raw" && action != "snap" && r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}

	target, err := url.Parse(camera.URL)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "摄像头地址无效")
		return
	}
	proxy := newCameraProxy(target, camera, false)
	cloned := r.Clone(r.Context())
	cloned.URL.Path = proxyPath
	cloned.URL.RawPath = ""
	cloned.RequestURI = ""
	proxy.ServeHTTP(w, cloned)
}

func (s *cameraStore) handleMJPEGCameraRoute(
	w http.ResponseWriter,
	r *http.Request,
	camera cameraDevice,
	action string,
	parts []string,
) {
	switch action {
	case "stream", "raw":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			methodNotAllowed(w, http.MethodGet+", "+http.MethodHead)
			return
		}
		target, err := mjpegSourceURL(camera)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "摄像头视频地址无效")
			return
		}
		newCameraProxy(target, camera, true).ServeHTTP(w, r)
	case "status":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		s.writeMJPEGStatus(w, camera)
	case "logs":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		writeJSON(w, http.StatusOK, []any{})
	case "settings":
		if r.Method == http.MethodPost {
			writeJSONError(w, http.StatusConflict, "原始 MJPEG 设备没有检测参数；请接入 YOLO 检测服务后设置")
			return
		}
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet+", "+http.MethodPost)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"mode":            cameraModeMJPEG,
			"debounce_frames": 0,
			"alert_cooldown":  0,
			"confidence":      0,
		})
	case "snap":
		writeJSONError(w, http.StatusNotFound, "原始 MJPEG 设备暂不提供检测截图")
	case "api":
		if len(parts) >= 3 {
			switch parts[2] {
			case "status":
				if r.Method == http.MethodGet {
					s.writeMJPEGStatus(w, camera)
					return
				}
			case "logs":
				if r.Method == http.MethodGet {
					writeJSON(w, http.StatusOK, []any{})
					return
				}
			}
		}
		writeJSONError(w, http.StatusNotFound, "接口不存在")
	default:
		writeJSONError(w, http.StatusNotFound, "接口不存在")
	}
}

func (s *cameraStore) writeMJPEGStatus(w http.ResponseWriter, camera cameraDevice) {
	probe := s.probeMJPEGCamera(camera)
	status := "摄像头视频离线"
	if probe.Online {
		status = "摄像头视频在线"
	}
	if probe.Detail != "" {
		status += " · " + probe.Detail
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"camera_online":     probe.Online,
		"mode":              cameraModeMJPEG,
		"detection_enabled": false,
		"person_count":      0,
		"alert_active":      false,
		"consecutive_frame": 0,
		"debounce_frames":   0,
		"alerts_today":      0,
		"total_alerts":      0,
		"frames_analyzed":   0,
		"fps":               0,
		"inference_ms":      0,
		"uptime_seconds":    0,
		"last_time":         probe.CheckedAt.Local().Format("2006-01-02 15:04:05"),
		"status_text":       status,
	})
}

func (s *cameraStore) probeMJPEGCamera(camera cameraDevice) cameraProbe {
	s.probeMu.Lock()
	cached, ok := s.probeCache[camera.ID]
	s.probeMu.Unlock()
	if ok && time.Since(cached.CheckedAt) < 5*time.Second {
		return cached
	}

	target, err := mjpegProbeURL(camera)
	if err != nil {
		return cameraProbe{CheckedAt: time.Now().UTC(), Detail: "地址无效"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return cameraProbe{CheckedAt: time.Now().UTC(), Detail: err.Error()}
	}
	request.Header.Set("Accept", "multipart/x-mixed-replace,image/*,*/*")
	if camera.Username != "" || camera.Password != "" {
		request.SetBasicAuth(camera.Username, camera.Password)
	}

	client := newCameraHTTPClient(camera)
	response, err := client.Do(request)
	if err == nil {
		_ = response.Body.Close()
	}
	client.CloseIdleConnections()

	probe := cameraProbe{CheckedAt: time.Now().UTC()}
	switch {
	case err != nil:
		probe.Detail = err.Error()
	case response.StatusCode < 200 || response.StatusCode >= 400:
		probe.Detail = response.Status
	default:
		probe.Online = true
		probe.Detail = response.Status
	}
	s.probeMu.Lock()
	s.probeCache[camera.ID] = probe
	s.probeMu.Unlock()
	return probe
}

func mjpegSourceURL(camera cameraDevice) (*url.URL, error) {
	target, err := url.Parse(camera.URL)
	if err != nil {
		return nil, err
	}
	if target.Path == "" || target.Path == "/" {
		// Android IP Camera exposes its control page at "/" and the actual
		// MJPEG feed at this path. Other MJPEG servers can pass an explicit path.
		target.Path = "/video/mjpeg"
		target.RawPath = ""
	}
	return target, nil
}

func mjpegProbeURL(camera cameraDevice) (*url.URL, error) {
	target, err := url.Parse(camera.URL)
	if err != nil {
		return nil, err
	}
	if target.Path == "" || target.Path == "/" {
		// Android IP Camera serves a lightweight info document which is safer
		// to poll than repeatedly opening a second MJPEG client.
		target.Path = "/info.json"
		target.RawPath = ""
	}
	return target, nil
}

func normalizeCameraMode(rawMode, normalizedURL string) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(rawMode))
	if mode == "" {
		mode = cameraModeAuto
	}
	switch mode {
	case cameraModeAuto:
		return inferCameraMode(normalizedURL, ""), nil
	case cameraModeDetector, cameraModeMJPEG, cameraModeROS:
		return mode, nil
	default:
		return "", errors.New("摄像头接入模式仅支持自动、检测服务、MJPEG 或 ROS")
	}
}

func inferCameraMode(normalizedURL, requestedMode string) string {
	if requestedMode == cameraModeDetector ||
		requestedMode == cameraModeMJPEG ||
		requestedMode == cameraModeROS {
		return requestedMode
	}
	parsed, err := url.Parse(normalizedURL)
	if err != nil {
		return cameraModeDetector
	}
	if parsed.Port() == "4444" || strings.HasSuffix(strings.ToLower(parsed.Path), "/video/mjpeg") {
		return cameraModeMJPEG
	}
	if parsed.Port() == "8095" ||
		strings.Contains(strings.ToLower(parsed.Path), "/api/ros/") {
		return cameraModeROS
	}
	return cameraModeDetector
}

func normalizeROSTopic(rawTopic string) (string, error) {
	topic := strings.TrimSpace(rawTopic)
	if topic == "" {
		topic = defaultROSTopic
	}
	if !strings.HasPrefix(topic, "/") {
		return "", errors.New("ROS 话题必须以 / 开头")
	}
	if len(topic) > 255 {
		return "", errors.New("ROS 话题名称过长")
	}
	if strings.ContainsAny(topic, " \t\r\n?#") || strings.Contains(topic, "//") {
		return "", errors.New("ROS 话题名称格式不正确")
	}
	for _, char := range topic[1:] {
		if (char >= 'a' && char <= 'z') ||
			(char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') ||
			char == '_' ||
			char == '/' {
			continue
		}
		return "", errors.New("ROS 话题名称只能包含字母、数字、下划线或斜杠")
	}
	return topic, nil
}

func preferredROSTopic(payload rosTopicsPayload) (string, error) {
	best := ""
	bestScore := 100
	for _, topic := range payload.Topics {
		if !topic.Available ||
			topic.Ambiguous ||
			len(topic.Publishers) > 1 ||
			strings.TrimSpace(topic.Name) == "" {
			continue
		}
		score := rosTopicScore(topic.Name)
		if score < bestScore {
			best = topic.Name
			bestScore = score
		}
	}
	if best == "" {
		return "", errors.New("没有可自动分配的 ROS 图像节点；请确认每个摄像头发布到独立话题")
	}
	return best, nil
}

func rosTopicScore(topic string) int {
	normalized := strings.ToLower(topic)
	switch {
	case strings.Contains(normalized, "farm_camera"):
		return 0
	case strings.HasSuffix(normalized, "/image_raw"):
		return 1
	case strings.Contains(normalized, "camera"):
		return 2
	case strings.Contains(normalized, "image"):
		return 3
	default:
		return 4
	}
}

func cameraSkipsTLSVerification(camera cameraDevice) bool {
	if camera.InsecureTLS {
		return true
	}
	host := strings.ToLower(strings.TrimSpace(camera.Host))
	if host == "localhost" || strings.HasSuffix(host, ".local") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast())
}

func normalizeCameraURL(rawAddress, portArgument string) (string, string, int, error) {
	rawAddress = strings.TrimSpace(rawAddress)
	if rawAddress == "" {
		return "", "", 0, errors.New("请输入摄像头 IP 或服务地址")
	}
	if !strings.Contains(rawAddress, "://") {
		rawAddress = "http://" + rawAddress
	}
	parsed, err := url.Parse(rawAddress)
	if err != nil {
		return "", "", 0, errors.New("摄像头地址格式不正确")
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", "", 0, errors.New("摄像头地址仅支持 http 或 https")
	}
	if parsed.User != nil {
		return "", "", 0, errors.New("摄像头地址不能包含用户名或密码")
	}
	if parsed.Fragment != "" {
		return "", "", 0, errors.New("摄像头地址不能包含片段")
	}
	hostname := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if hostname == "" {
		return "", "", 0, errors.New("摄像头地址缺少主机名")
	}
	if strings.ContainsAny(hostname, " \t\r\n") {
		return "", "", 0, errors.New("摄像头地址格式不正确")
	}

	port := 0
	if parsed.Port() != "" {
		port, err = strconv.Atoi(parsed.Port())
		if err != nil {
			return "", "", 0, errors.New("摄像头端口格式不正确")
		}
	}
	portArgument = strings.TrimSpace(portArgument)
	if portArgument != "" {
		port, err = strconv.Atoi(portArgument)
		if err != nil {
			return "", "", 0, errors.New("摄像头端口格式不正确")
		}
	}
	if port == 0 {
		if parsed.Scheme == "https" {
			port = 443
		} else {
			port = 8080
		}
	}
	if port < 1 || port > 65535 {
		return "", "", 0, errors.New("摄像头端口必须在 1 到 65535 之间")
	}

	host := net.JoinHostPort(hostname, strconv.Itoa(port))
	path := strings.TrimRight(parsed.EscapedPath(), "/")
	normalized := parsed.Scheme + "://" + host + path
	if parsed.RawQuery != "" {
		normalized += "?" + parsed.RawQuery
	}
	return normalized, hostname, port, nil
}

func cameraPortArgument(value any) (string, error) {
	switch typed := value.(type) {
	case nil:
		return "", nil
	case string:
		return strings.TrimSpace(typed), nil
	case float64:
		if typed != float64(int(typed)) {
			return "", errors.New("摄像头端口必须是整数")
		}
		return strconv.Itoa(int(typed)), nil
	case json.Number:
		return typed.String(), nil
	default:
		return "", errors.New("摄像头端口格式不正确")
	}
}

func defaultCameraName(host string) string {
	return truncate("摄像头 · "+host, 60)
}

func rosCameraFromInput(input cameraInput) (cameraDevice, error) {
	rawAddress := strings.TrimSpace(input.Address)
	if rawAddress == "" {
		rawAddress = strings.TrimSpace(input.URL)
	}
	portValue, err := cameraPortArgument(input.Port)
	if err != nil {
		return cameraDevice{}, err
	}
	normalized, host, port, err := normalizeCameraURL(rawAddress, portValue)
	if err != nil {
		return cameraDevice{}, err
	}
	topic, err := normalizeROSTopic(input.ROSTopic)
	if err != nil {
		return cameraDevice{}, err
	}
	return cameraDevice{
		URL:         normalized,
		Host:        host,
		Port:        port,
		Mode:        cameraModeROS,
		ROSTopic:    topic,
		Username:    truncate(strings.TrimSpace(input.Username), 120),
		Password:    input.Password,
		InsecureTLS: input.InsecureTLS,
	}, nil
}

func rosServiceURL(camera cameraDevice, route string) (*url.URL, error) {
	target, err := url.Parse(camera.URL)
	if err != nil {
		return nil, err
	}
	target.Path = strings.TrimRight(target.Path, "/") + route
	target.RawPath = ""
	return target, nil
}

func fetchROSTopics(camera cameraDevice) (rosTopicsPayload, error) {
	var topics rosTopicsPayload
	if err := doROSRequest(camera, http.MethodGet, "/api/ros/topics", nil, &topics); err != nil {
		return rosTopicsPayload{}, err
	}
	if topics.Topics == nil {
		topics.Topics = []rosTopicInfo{}
	}
	return topics, nil
}

func switchROSTopic(camera cameraDevice, topic string) error {
	payload := map[string]string{"topic": topic}
	var response map[string]any
	return doROSRequest(camera, http.MethodPost, "/api/ros/topic", payload, &response)
}

func doROSRequest(
	camera cameraDevice,
	method string,
	route string,
	payload any,
	result any,
) error {
	target, err := rosServiceURL(camera, route)
	if err != nil {
		return errors.New("ROS 检测服务地址无效")
	}
	var body io.Reader
	if payload != nil {
		encoded, encodeErr := json.Marshal(payload)
		if encodeErr != nil {
			return encodeErr
		}
		body = strings.NewReader(string(encoded))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Cache-Control", "no-store")
	if payload != nil {
		request.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	if camera.Username != "" || camera.Password != "" {
		request.SetBasicAuth(camera.Username, camera.Password)
	}

	client := newCameraHTTPClient(camera)
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxROSResponseSize+1))
	if err != nil {
		return err
	}
	if len(data) > maxROSResponseSize {
		return errors.New("ROS 检测服务响应过大")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var failure struct {
			Error  string `json:"error"`
			Detail string `json:"detail"`
		}
		_ = json.Unmarshal(data, &failure)
		message := strings.TrimSpace(failure.Error)
		if message == "" {
			message = strings.TrimSpace(failure.Detail)
		}
		if message == "" {
			message = response.Status
		}
		return errors.New(message)
	}
	if result == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, result); err != nil {
		return errors.New("ROS 检测服务返回了无效 JSON")
	}
	return nil
}

func ensureSingleJSONValue(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("请求只能包含一个 JSON 对象")
		}
		return err
	}
	return nil
}
