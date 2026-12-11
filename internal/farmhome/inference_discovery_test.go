package farmhome

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProbeInferenceServiceDetectsReportedEngine(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/inference" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"engine":"npu","backend":"Huawei Ascend NPU","available":true}`))
	}))
	defer server.Close()

	node, ok := probeInferenceService(context.Background(), server.Client(), server.URL)
	if !ok {
		t.Fatal("expected inference service to be discovered")
	}
	if node.Engine != "npu" || !node.Available {
		t.Fatalf("unexpected node: %#v", node)
	}
}

func TestProbeInferenceServiceFallsBackToStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/status" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"compute_device":"CUDA GPU","available":false}`))
	}))
	defer server.Close()

	node, ok := probeInferenceService(context.Background(), server.Client(), server.URL)
	if !ok {
		t.Fatal("expected status fallback to be discovered")
	}
	if node.Engine != "gpu" || node.Available {
		t.Fatalf("unexpected node: %#v", node)
	}
}

func TestInferenceDiscoveryRejectsNonPost(t *testing.T) {
	store := &inferenceNodeStore{}
	request := httptest.NewRequest(http.MethodPut, "/api/inference/discover", nil)
	response := httptest.NewRecorder()
	store.handleDiscovery(response, request)
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusMethodNotAllowed)
	}
}
