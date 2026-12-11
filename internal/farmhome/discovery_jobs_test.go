package farmhome

import (
	"context"
	"testing"
	"time"
)

func TestDiscoveryJobCompletesAsynchronously(t *testing.T) {
	job := startDiscoveryJob("test", func(ctx context.Context) (any, error) {
		time.Sleep(20 * time.Millisecond)
		return map[string]any{"value": 42}, nil
	})
	if job.ID == "" {
		t.Fatal("expected a job ID")
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		current, ok := getDiscoveryJob(job.ID, "test")
		if !ok {
			t.Fatal("job disappeared")
		}
		if current.Status == "complete" {
			result := current.Result.(map[string]any)
			if result["value"] != 42 {
				t.Fatalf("unexpected result: %#v", result)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("job did not complete")
}

func TestDiscoveryJobRejectsWrongKind(t *testing.T) {
	job := startDiscoveryJob("camera-test", func(ctx context.Context) (any, error) {
		return nil, nil
	})
	if _, ok := getDiscoveryJob(job.ID, "inference-test"); ok {
		t.Fatal("job was exposed to the wrong discovery kind")
	}
}
