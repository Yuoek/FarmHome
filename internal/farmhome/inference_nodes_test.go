package farmhome

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestInferenceNodesConfigurePersistProbeAndDetect(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/inference":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"engine":"gpu","backend":"CUDA GPU","available":true}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/detect":
			if r.URL.Query().Get("confidence") != "0.55" {
				t.Errorf("confidence = %q", r.URL.Query().Get("confidence"))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"engine":"gpu",
				"inference_ms":12,
				"detections":[{
					"class_id":0,
					"label":"person",
					"confidence":0.91,
					"left":0.1,
					"top":0.2,
					"right":0.4,
					"bottom":0.8
				}]
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()

	path := filepath.Join(t.TempDir(), "inference_nodes.json")
	store, err := newInferenceNodeStore(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.set("gpu", inferenceNodeInput{
		Name: "GPU workstation",
		URL:  backend.URL,
	})
	if err != nil {
		t.Fatal(err)
	}

	views := store.views()
	var gpu inferenceNodeView
	for _, view := range views {
		if view.Engine == "gpu" {
			gpu = view
		}
	}
	if !gpu.Available || !strings.Contains(gpu.Detail, "CUDA") {
		t.Fatalf("unexpected GPU node view: %#v", gpu)
	}

	detect := httptest.NewRequest(
		http.MethodPost,
		"/api/inference/detect/gpu?confidence=0.55",
		strings.NewReader("jpeg-frame"),
	)
	detect.Header.Set("Content-Type", "image/jpeg")
	response := httptest.NewRecorder()
	store.handleDetect(response, detect)
	if response.Code != http.StatusOK {
		t.Fatalf("detect status = %d, body = %s", response.Code, response.Body.String())
	}
	var result struct {
		Detections []map[string]any `json:"detections"`
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if len(result.Detections) != 1 || result.Detections[0]["label"] != "person" {
		t.Fatalf("unexpected detect result: %#v", result)
	}

	reloaded, err := newInferenceNodeStore(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	node, ok := reloaded.get("gpu")
	if !ok || node.URL != backend.URL || node.Name != "GPU workstation" {
		t.Fatalf("persisted node = %#v", node)
	}
}

func TestInferenceNodeRejectsMismatchedBackend(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"engine":"gpu","available":true}`))
	}))
	defer backend.Close()

	store, err := newInferenceNodeStore("", map[string]string{
		"npu": backend.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	views := store.views()
	for _, view := range views {
		if view.Engine != "npu" {
			continue
		}
		if view.Available {
			t.Fatalf("mismatched NPU node became available: %#v", view)
		}
		if !strings.Contains(view.Detail, "不一致") {
			t.Fatalf("mismatch detail = %q", view.Detail)
		}
		return
	}
	t.Fatal("NPU node missing from views")
}

func TestInferenceNodeModelMustBeReady(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"engine":"npu","available":false}`))
	}))
	defer backend.Close()

	store, err := newInferenceNodeStore("", map[string]string{
		"npu": backend.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range store.views() {
		if view.Engine == "npu" {
			if view.Available {
				t.Fatalf("unready NPU node became available: %#v", view)
			}
			if !strings.Contains(view.Detail, "尚未就绪") {
				t.Fatalf("unready detail = %q", view.Detail)
			}
			return
		}
	}
	t.Fatal("NPU node missing from views")
}

func TestBackendCPUInferenceNodeCanBeConfiguredAndUsed(t *testing.T) {
	var gotFrame string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/inference":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"engine":"cpu","backend":"CPU YOLO","available":true}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/detect":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			gotFrame = string(body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"engine":"cpu","detections":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()

	store, err := newInferenceNodeStore("", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.set("cpu", inferenceNodeInput{
		Name: "LAN CPU worker",
		URL:  backend.URL,
	}); err != nil {
		t.Fatal(err)
	}

	views := store.views()
	if len(views) != 1 || views[0].Engine != "cpu" || views[0].Builtin ||
		!views[0].Available {
		t.Fatalf("unexpected CPU node views: %#v", views)
	}

	request := httptest.NewRequest(
		http.MethodPost,
		"/api/inference/detect/cpu?confidence=0.40",
		strings.NewReader("jpeg-through-go"),
	)
	request.Header.Set("Content-Type", "image/jpeg")
	response := httptest.NewRecorder()
	store.handleDetect(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("detect status = %d, body = %s", response.Code, response.Body.String())
	}
	if gotFrame != "jpeg-through-go" {
		t.Fatalf("CPU node received %q", gotFrame)
	}
}

func TestBuiltinCPUIsRetainedWhenBackendCPUNIsNotConfigured(t *testing.T) {
	store, err := newInferenceNodeStore("", nil)
	if err != nil {
		t.Fatal(err)
	}
	views := store.views()
	if len(views) != 1 || views[0].Engine != "cpu" || !views[0].Builtin {
		t.Fatalf("unexpected default CPU view: %#v", views)
	}

	request := httptest.NewRequest(
		http.MethodPost,
		"/api/inference/detect/cpu",
		strings.NewReader("jpeg-frame"),
	)
	response := httptest.NewRecorder()
	store.handleDetect(response, request)
	if response.Code != http.StatusConflict {
		t.Fatalf("detect status = %d, want %d", response.Code, http.StatusConflict)
	}
}
