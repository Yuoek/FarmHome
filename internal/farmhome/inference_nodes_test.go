package farmhome

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestInferenceNodeExposesModelsAndForwardsSelection(t *testing.T) {
	var gotModel string
	var gotTarget string
	var gotOwner string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/inference":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"engine":"cpu",
				"backend":"PyTorch CPU",
				"available":true,
				"model":"yolo8",
				"models":[
					{"id":"yolo26","name":"YOLO26n Exp","file":"yolo26Exp.pt"},
					{"id":"yolo8","name":"YOLOv8n Exp","file":"yolo8Exp.pt","recommended":true},
					{"id":"yolo5","name":"YOLOv5n Exp","file":"yolo5Exp.pt"}
				]
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/detect":
			gotModel = r.URL.Query().Get("model")
			gotTarget = r.URL.Query().Get("target")
			gotOwner = r.URL.Query().Get("owner")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"engine":"cpu","model":"yolo5","detections":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()

	store, err := newInferenceNodeStore("", map[string]string{"cpu": backend.URL})
	if err != nil {
		t.Fatal(err)
	}
	views := store.views()
	if len(views) != 1 || len(views[0].Models) != 3 || views[0].SelectedModel != "yolo8" {
		t.Fatalf("unexpected CPU models: %#v", views)
	}
	if views[0].Models[1].File != "yolo8Exp.pt" || !views[0].Models[1].Recommended {
		t.Fatalf("unexpected model metadata: %#v", views[0].Models[1])
	}

	request := httptest.NewRequest(
		http.MethodPost,
		"/api/inference/detect/cpu?confidence=0.35&model=yolo5&target=horse&owner=1",
		strings.NewReader("jpeg-frame"),
	)
	request.Header.Set("Content-Type", "image/jpeg")
	response := httptest.NewRecorder()
	store.handleDetect(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("detect status = %d, body = %s", response.Code, response.Body.String())
	}
	if gotModel != "yolo5" || gotTarget != "horse" || gotOwner != "1" {
		t.Fatalf("queries = model %q, target %q, owner %q", gotModel, gotTarget, gotOwner)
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

func TestInferenceOwnerPhotoIsProxiedWithName(t *testing.T) {
	var gotName string
	var gotPhoto string
	var gotMatch string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/inference":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"engine":"cpu","backend":"CPU","available":true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/owners":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"available":true,"backend":"orb","samples":1,"names":["主人"]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/owners":
			gotName = r.URL.Query().Get("name")
			body, _ := io.ReadAll(r.Body)
			gotPhoto = string(body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"ok":true,"samples":1}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/owners/match":
			body, _ := io.ReadAll(r.Body)
			gotMatch = string(body)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"matched":true,"name":"主人","box":[0.1,0.2,0.4,0.6]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()

	store, err := newInferenceNodeStore("", map[string]string{"cpu": backend.URL})
	if err != nil {
		t.Fatal(err)
	}
	statusRequest := httptest.NewRequest(http.MethodGet, "/api/inference/owners/cpu", nil)
	statusResponse := httptest.NewRecorder()
	store.handleOwner(statusResponse, statusRequest)
	if statusResponse.Code != http.StatusOK || !strings.Contains(statusResponse.Body.String(), `"samples":1`) {
		t.Fatalf("owner status = %d, body = %s", statusResponse.Code, statusResponse.Body.String())
	}

	uploadRequest := httptest.NewRequest(
		http.MethodPost,
		"/api/inference/owners/cpu?name="+url.QueryEscape("主人"),
		strings.NewReader("owner-jpeg"),
	)
	uploadRequest.Header.Set("Content-Type", "image/jpeg")
	uploadResponse := httptest.NewRecorder()
	store.handleOwner(uploadResponse, uploadRequest)
	if uploadResponse.Code != http.StatusCreated {
		t.Fatalf("owner upload status = %d, body = %s", uploadResponse.Code, uploadResponse.Body.String())
	}
	if gotName != "主人" || gotPhoto != "owner-jpeg" {
		t.Fatalf("forwarded owner name=%q photo=%q", gotName, gotPhoto)
	}

	matchRequest := httptest.NewRequest(
		http.MethodPost,
		"/api/inference/owners/cpu/match",
		strings.NewReader("family-frame"),
	)
	matchRequest.Header.Set("Content-Type", "image/jpeg")
	matchResponse := httptest.NewRecorder()
	store.handleOwner(matchResponse, matchRequest)
	if matchResponse.Code != http.StatusOK || gotMatch != "family-frame" ||
		!strings.Contains(matchResponse.Body.String(), `"matched":true`) {
		t.Fatalf("owner match status=%d body=%s frame=%q", matchResponse.Code, matchResponse.Body.String(), gotMatch)
	}
}
