package farmhome

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	inferenceNodeFileVersion = 1
	maxInferenceFrameSize    = 16 << 20
	maxInferenceResponseSize = 2 << 20
)

var errInferenceNodeNotFound = errors.New("推理节点不存在")

type inferenceNodeConfig struct {
	Engine      string    `json:"engine"`
	Name        string    `json:"name"`
	URL         string    `json:"url,omitempty"`
	Username    string    `json:"username,omitempty"`
	Password    string    `json:"password,omitempty"`
	InsecureTLS bool      `json:"insecure_tls,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type inferenceNodeFile struct {
	Version int                   `json:"version"`
	Nodes   []inferenceNodeConfig `json:"nodes"`
}

type inferenceNodeView struct {
	Engine         string `json:"engine"`
	Name           string `json:"name"`
	URL            string `json:"url,omitempty"`
	Builtin        bool   `json:"builtin"`
	Available      bool   `json:"available"`
	Detail         string `json:"detail"`
	HasCredentials bool   `json:"has_credentials"`
}

type inferenceNodeInput struct {
	Name        string `json:"name"`
	URL         string `json:"url"`
	Username    string `json:"username"`
	Password    string `json:"password"`
	InsecureTLS bool   `json:"insecure_tls"`
}

type inferenceProbe struct {
	CheckedAt time.Time
	Available bool
	Detail    string
}

type inferenceNodeStore struct {
	mu         sync.RWMutex
	nodes      map[string]inferenceNodeConfig
	path       string
	persistMu  sync.Mutex
	probeMu    sync.Mutex
	probeCache map[string]inferenceProbe
}

func newInferenceNodeStore(path string, seeds map[string]string) (*inferenceNodeStore, error) {
	store := &inferenceNodeStore{
		nodes:      make(map[string]inferenceNodeConfig),
		path:       strings.TrimSpace(path),
		probeCache: make(map[string]inferenceProbe),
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

	now := time.Now().UTC()
	for engine, rawURL := range seeds {
		normalizedEngine := normalizeInferenceEngine(engine)
		normalizedURL, _, _, err := normalizeCameraURL(strings.TrimSpace(rawURL), "")
		if rawURL == "" || err != nil || normalizedEngine == "" {
			continue
		}
		store.nodes[normalizedEngine] = inferenceNodeConfig{
			Engine:    normalizedEngine,
			Name:      defaultInferenceNodeName(normalizedEngine),
			URL:       normalizedURL,
			UpdatedAt: now,
		}
	}
	if store.path != "" && len(store.nodes) > 0 {
		if err := store.save(); err != nil {
			return nil, fmt.Errorf("保存推理节点配置失败: %w", err)
		}
	}
	return store, nil
}

func (s *inferenceNodeStore) load() error {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	var stored inferenceNodeFile
	if err := json.Unmarshal(data, &stored); err != nil {
		return fmt.Errorf("读取推理节点文件失败: %w", err)
	}
	if stored.Version != inferenceNodeFileVersion {
		return fmt.Errorf("不支持的推理节点文件版本: %d", stored.Version)
	}
	for _, node := range stored.Nodes {
		engine := normalizeInferenceEngine(node.Engine)
		if engine == "" {
			continue
		}
		normalized, _, _, err := normalizeCameraURL(node.URL, "")
		if err != nil {
			return fmt.Errorf("推理节点 %q 的地址无效: %w", node.Name, err)
		}
		node.Engine = engine
		node.URL = normalized
		if strings.TrimSpace(node.Name) == "" {
			node.Name = defaultInferenceNodeName(engine)
		}
		s.nodes[engine] = node
	}
	return nil
}

func (s *inferenceNodeStore) save() error {
	s.mu.RLock()
	nodes := make([]inferenceNodeConfig, 0, len(s.nodes))
	for _, node := range s.nodes {
		nodes = append(nodes, node)
	}
	s.mu.RUnlock()
	return s.write(nodes)
}

func (s *inferenceNodeStore) saveLocked() error {
	nodes := make([]inferenceNodeConfig, 0, len(s.nodes))
	for _, node := range s.nodes {
		nodes = append(nodes, node)
	}
	return s.write(nodes)
}

func (s *inferenceNodeStore) write(nodes []inferenceNodeConfig) error {
	if s.path == "" {
		return nil
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	sort.Slice(nodes, func(i, j int) bool {
		return nodes[i].Engine < nodes[j].Engine
	})
	data, err := json.MarshalIndent(inferenceNodeFile{
		Version: inferenceNodeFileVersion,
		Nodes:   nodes,
	}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".inference-nodes-*.tmp")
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

func (s *inferenceNodeStore) set(engine string, input inferenceNodeInput) (inferenceNodeConfig, error) {
	engine = normalizeInferenceEngine(engine)
	if engine == "" {
		return inferenceNodeConfig{}, errors.New("不支持的推理引擎")
	}
	normalized, _, _, err := normalizeCameraURL(strings.TrimSpace(input.URL), "")
	if err != nil {
		return inferenceNodeConfig{}, err
	}
	name := truncate(strings.TrimSpace(input.Name), 60)
	if name == "" {
		name = defaultInferenceNodeName(engine)
	}
	node := inferenceNodeConfig{
		Engine:      engine,
		Name:        name,
		URL:         normalized,
		Username:    truncate(strings.TrimSpace(input.Username), 120),
		Password:    input.Password,
		InsecureTLS: input.InsecureTLS,
		UpdatedAt:   time.Now().UTC(),
	}

	s.mu.Lock()
	previous, existed := s.nodes[engine]
	s.nodes[engine] = node
	err = s.saveLocked()
	if err != nil {
		if existed {
			s.nodes[engine] = previous
		} else {
			delete(s.nodes, engine)
		}
	}
	s.mu.Unlock()
	if err != nil {
		return inferenceNodeConfig{}, err
	}
	s.invalidateProbe(engine)
	return node, nil
}

func (s *inferenceNodeStore) remove(engine string) error {
	engine = normalizeInferenceEngine(engine)
	if engine == "" {
		return errors.New("不支持的推理引擎")
	}
	s.mu.Lock()
	node, ok := s.nodes[engine]
	if !ok {
		s.mu.Unlock()
		return errInferenceNodeNotFound
	}
	delete(s.nodes, engine)
	err := s.saveLocked()
	if err != nil {
		s.nodes[engine] = node
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.invalidateProbe(engine)
	return nil
}

func (s *inferenceNodeStore) get(engine string) (inferenceNodeConfig, bool) {
	engine = normalizeInferenceEngine(engine)
	s.mu.RLock()
	defer s.mu.RUnlock()
	node, ok := s.nodes[engine]
	return node, ok
}

func (s *inferenceNodeStore) invalidateProbe(engine string) {
	s.probeMu.Lock()
	delete(s.probeCache, engine)
	s.probeMu.Unlock()
}

func (s *inferenceNodeStore) views() []inferenceNodeView {
	s.mu.RLock()
	nodes := make([]inferenceNodeConfig, 0, len(s.nodes))
	for _, node := range s.nodes {
		nodes = append(nodes, node)
	}
	s.mu.RUnlock()
	sort.Slice(nodes, func(i, j int) bool {
		return nodes[i].Engine < nodes[j].Engine
	})

	views := make([]inferenceNodeView, 0, len(nodes)+1)
	if _, configured := s.get("cpu"); !configured {
		views = append(views, inferenceNodeView{
			Engine:    "cpu",
			Name:      "手机 CPU",
			Builtin:   true,
			Available: true,
			Detail:    "App 内置 TFLite 推理；后端未配置 CPU 节点",
		})
	}

	type probeResult struct {
		node  inferenceNodeConfig
		probe inferenceProbe
	}
	results := make(chan probeResult, len(nodes))
	for _, node := range nodes {
		go func(current inferenceNodeConfig) {
			results <- probeResult{node: current, probe: s.probe(current)}
		}(node)
	}
	for range nodes {
		result := <-results
		node := result.node
		views = append(views, inferenceNodeView{
			Engine:         node.Engine,
			Name:           node.Name,
			URL:            node.URL,
			Available:      result.probe.Available,
			Detail:         result.probe.Detail,
			HasCredentials: node.Username != "" || node.Password != "",
		})
	}
	sort.Slice(views, func(i, j int) bool {
		return inferenceEngineOrder(views[i].Engine) < inferenceEngineOrder(views[j].Engine)
	})
	return views
}

func (s *inferenceNodeStore) probe(node inferenceNodeConfig) inferenceProbe {
	s.probeMu.Lock()
	cached, ok := s.probeCache[node.Engine]
	s.probeMu.Unlock()
	if ok && time.Since(cached.CheckedAt) < 5*time.Second {
		return cached
	}

	probe := inferenceProbe{CheckedAt: time.Now().UTC()}
	target, err := inferenceNodeRoute(node.URL, "/api/inference")
	if err != nil {
		probe.Detail = "节点地址无效"
	} else {
		probe = s.requestProbe(node, target)
		if probe.Detail == "接口不存在" {
			fallback, fallbackErr := inferenceNodeRoute(node.URL, "/api/status")
			if fallbackErr == nil {
				probe = s.requestProbe(node, fallback)
			}
		}
	}
	s.probeMu.Lock()
	s.probeCache[node.Engine] = probe
	s.probeMu.Unlock()
	return probe
}

func (s *inferenceNodeStore) requestProbe(node inferenceNodeConfig, target *url.URL) inferenceProbe {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return inferenceProbe{CheckedAt: time.Now().UTC(), Detail: err.Error()}
	}
	request.Header.Set("Accept", "application/json")
	if node.Username != "" || node.Password != "" {
		request.SetBasicAuth(node.Username, node.Password)
	}
	client := newCameraHTTPClient(inferenceNodeCamera(node))
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		return inferenceProbe{CheckedAt: time.Now().UTC(), Detail: err.Error()}
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return inferenceProbe{CheckedAt: time.Now().UTC(), Detail: "接口不存在"}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return inferenceProbe{CheckedAt: time.Now().UTC(), Detail: response.Status}
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxROSResponseSize))
	if err != nil {
		return inferenceProbe{CheckedAt: time.Now().UTC(), Detail: err.Error()}
	}
	var payload map[string]any
	if len(data) > 0 {
		_ = json.Unmarshal(data, &payload)
	}
	if available, ok := payload["available"].(bool); ok && !available {
		return inferenceProbe{
			CheckedAt: time.Now().UTC(),
			Detail:    "节点在线，但推理模型尚未就绪",
		}
	}
	reported := strings.ToLower(firstString(payload,
		"engine", "inference_engine", "backend_type", "inference_backend", "compute_device"))
	if reported != "" && !inferenceLabelMatches(node.Engine, reported) {
		return inferenceProbe{
			CheckedAt: time.Now().UTC(),
			Detail:    fmt.Sprintf("节点报告为 %s，与配置的 %s 不一致", reported, node.Engine),
		}
	}
	label := firstString(payload, "backend", "inference_backend", "compute_device")
	if label == "" {
		label = reported
	}
	if label == "" {
		label = response.Status
	}
	return inferenceProbe{
		CheckedAt: time.Now().UTC(),
		Available: true,
		Detail:    "节点在线 · " + label,
	}
}

func (s *inferenceNodeStore) proxyDetection(
	w http.ResponseWriter,
	r *http.Request,
	engine string,
) {
	engine = normalizeInferenceEngine(engine)
	node, ok := s.get(engine)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "推理节点尚未配置")
		return
	}
	target, err := inferenceNodeRoute(node.URL, "/api/detect")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "推理节点地址无效")
		return
	}
	if confidence := r.URL.Query().Get("confidence"); confidence != "" {
		query := target.Query()
		query.Set("confidence", confidence)
		target.RawQuery = query.Encode()
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxInferenceFrameSize))
	if err != nil || len(body) == 0 {
		writeJSONError(w, http.StatusBadRequest, "推理帧为空或过大")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		target.String(),
		bytes.NewReader(body),
	)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "无法创建推理请求")
		return
	}
	request.Header.Set("Content-Type", "image/jpeg")
	request.Header.Set("Accept", "application/json")
	if node.Username != "" || node.Password != "" {
		request.SetBasicAuth(node.Username, node.Password)
	}
	client := newCameraHTTPClient(inferenceNodeCamera(node))
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "推理节点不可达: "+err.Error())
		return
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxInferenceResponseSize+1))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "读取推理结果失败")
		return
	}
	if len(data) > maxInferenceResponseSize {
		writeJSONError(w, http.StatusBadGateway, "推理节点响应过大")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(response.StatusCode)
	_, _ = w.Write(data)
}

func (s *inferenceNodeStore) handleNodes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nodes": s.views(),
	})
}

func (s *inferenceNodeStore) handleNode(w http.ResponseWriter, r *http.Request) {
	engine := normalizeInferenceEngine(strings.Trim(strings.TrimPrefix(
		r.URL.Path,
		"/api/inference/nodes/",
	), "/"))
	if engine == "" {
		writeJSONError(w, http.StatusNotFound, "推理节点不存在")
		return
	}
	switch r.Method {
	case http.MethodPut, http.MethodPost:
		if !isJSONRequest(r) {
			writeJSONError(w, http.StatusUnsupportedMediaType, "请求格式必须为 JSON")
			return
		}
		var input inferenceNodeInput
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCameraBodySize))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil || ensureSingleJSONValue(decoder) != nil {
			writeJSONError(w, http.StatusBadRequest, "推理节点信息格式不正确")
			return
		}
		node, err := s.set(engine, input)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"engine": node.Engine,
			"name":   node.Name,
			"url":    node.URL,
			"ok":     true,
		})
	case http.MethodDelete:
		err := s.remove(engine)
		switch {
		case errors.Is(err, errInferenceNodeNotFound):
			writeJSONError(w, http.StatusNotFound, err.Error())
		case err != nil:
			writeJSONError(w, http.StatusInternalServerError, "删除推理节点失败")
		default:
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "engine": engine})
		}
	default:
		methodNotAllowed(w, http.MethodPut+", "+http.MethodDelete)
	}
}

func (s *inferenceNodeStore) handleDetect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	engine := normalizeInferenceEngine(strings.Trim(strings.TrimPrefix(
		r.URL.Path,
		"/api/inference/detect/",
	), "/"))
	if engine == "" {
		writeJSONError(w, http.StatusBadRequest, "不支持的推理引擎")
		return
	}
	if _, configured := s.get(engine); !configured {
		if engine == "cpu" {
			writeJSONError(w, http.StatusConflict, "后端尚未配置 CPU 推理节点")
		} else {
			writeJSONError(w, http.StatusNotFound, "推理节点尚未配置")
		}
		return
	}
	s.proxyDetection(w, r, engine)
}

func normalizeInferenceEngine(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "cpu":
		return "cpu"
	case "npu", "ascend", "cann":
		return "npu"
	case "gpu", "cuda", "opencl", "vulkan":
		return "gpu"
	default:
		return ""
	}
}

func defaultInferenceNodeName(engine string) string {
	switch normalizeInferenceEngine(engine) {
	case "npu":
		return "NPU 推理节点"
	case "gpu":
		return "GPU 推理节点"
	default:
		return "CPU 推理节点"
	}
}

func inferenceEngineOrder(engine string) int {
	switch normalizeInferenceEngine(engine) {
	case "cpu":
		return 0
	case "npu":
		return 1
	case "gpu":
		return 2
	default:
		return 3
	}
}

func inferenceLabelMatches(engine, label string) bool {
	label = strings.ToLower(label)
	switch normalizeInferenceEngine(engine) {
	case "npu":
		return strings.Contains(label, "npu") ||
			strings.Contains(label, "neural") ||
			strings.Contains(label, "tpu") ||
			strings.Contains(label, "cann")
	case "gpu":
		return strings.Contains(label, "gpu") ||
			strings.Contains(label, "cuda") ||
			strings.Contains(label, "opencl") ||
			strings.Contains(label, "vulkan")
	case "cpu":
		return strings.Contains(label, "cpu")
	default:
		return false
	}
}

func firstString(values map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := values[key].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func inferenceNodeRoute(baseURL, route string) (*url.URL, error) {
	target, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}
	target.Path = strings.TrimRight(target.Path, "/") + route
	target.RawPath = ""
	return target, nil
}

func inferenceNodeCamera(node inferenceNodeConfig) cameraDevice {
	host := ""
	if parsed, err := url.Parse(node.URL); err == nil {
		host = parsed.Hostname()
	}
	return cameraDevice{
		URL:         node.URL,
		Host:        host,
		InsecureTLS: node.InsecureTLS,
	}
}
