package farmhome

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBrowserAlertPersistsSnapshotAndLog(t *testing.T) {
	dir := t.TempDir()
	cameraPath := filepath.Join(dir, "camera_devices.json")
	store := &cameraStore{path: cameraPath}
	alertStore := store.browserAlertStore()
	image := []byte{0xff, 0xd8, 0xff, 0xd9}
	alert, err := alertStore.record("camera-1", "cpu", 2, image)
	if err != nil {
		t.Fatal(err)
	}
	if alert.Count != 2 || alert.Engine != "cpu" || !strings.HasPrefix(alert.Snap, "browser/") {
		t.Fatalf("unexpected alert: %#v", alert)
	}
	snapshot, ok := alertStore.snapshotPath(alert.Snap)
	if !ok {
		t.Fatal("snapshot path was rejected")
	}
	if data, err := os.ReadFile(snapshot); err != nil || len(data) != len(image) {
		t.Fatalf("snapshot read = %d bytes, err=%v", len(data), err)
	}

	reloaded := newBrowserAlertStore(cameraPath)
	alerts := reloaded.list("camera-1")
	if len(alerts) != 1 || alerts[0].ID != alert.ID {
		t.Fatalf("reloaded alerts = %#v", alerts)
	}
}

func TestBrowserAlertCooldownPreventsDuplicateFlood(t *testing.T) {
	store := newBrowserAlertStore("")
	image := []byte{0xff, 0xd8, 0xff, 0xd9}
	first, err := store.record("camera-1", "cpu", 1, image)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.record("camera-1", "cpu", 1, image)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID {
		t.Fatalf("duplicate alert IDs differ: %s != %s", first.ID, second.ID)
	}
	if alerts := store.list("camera-1"); len(alerts) != 1 {
		t.Fatalf("alerts = %d, want 1", len(alerts))
	}
}

func TestBrowserAlertRejectsInvalidSnapshotPath(t *testing.T) {
	store := newBrowserAlertStore("")
	if _, ok := store.snapshotPath("browser/../secret.jpg"); ok {
		t.Fatal("path traversal snapshot was accepted")
	}
}

func TestBrowserAlertRoutesLogAndSnapshot(t *testing.T) {
	dir := t.TempDir()
	store := &cameraStore{
		path: filepath.Join(dir, "camera_devices.json"),
		cameras: map[string]cameraDevice{
			"cam-1": {
				ID:   "cam-1",
				Name: "Camera",
				URL:  "https://192.0.2.10:4444",
				Mode: cameraModeMJPEG,
			},
		},
	}
	alertRequest := httptest.NewRequest(
		http.MethodPost,
		"/api/cameras/cam-1/alert?count=2&engine=cpu",
		strings.NewReader(string([]byte{0xff, 0xd8, 0xff, 0xd9})),
	)
	alertRequest.Header.Set("Content-Type", "image/jpeg")
	alertResponse := httptest.NewRecorder()
	store.handleCameraRoute(alertResponse, alertRequest)
	if alertResponse.Code != http.StatusCreated {
		t.Fatalf("alert status = %d, body=%s", alertResponse.Code, alertResponse.Body.String())
	}

	logsResponse := httptest.NewRecorder()
	store.handleCameraRoute(
		logsResponse,
		httptest.NewRequest(http.MethodGet, "/api/cameras/cam-1/logs", nil),
	)
	if logsResponse.Code != http.StatusOK {
		t.Fatalf("logs status = %d", logsResponse.Code)
	}
	var logs []browserAlert
	if err := json.NewDecoder(logsResponse.Body).Decode(&logs); err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 || logs[0].Count != 2 || logs[0].Engine != "cpu" {
		t.Fatalf("unexpected logs: %#v", logs)
	}

	snapshotResponse := httptest.NewRecorder()
	store.handleCameraRoute(
		snapshotResponse,
		httptest.NewRequest(
			http.MethodGet,
			"/api/cameras/cam-1/snap/"+strings.TrimPrefix(logs[0].Snap, "/"),
			nil,
		),
	)
	if snapshotResponse.Code != http.StatusOK || snapshotResponse.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("snapshot status=%d type=%q", snapshotResponse.Code, snapshotResponse.Header().Get("Content-Type"))
	}
}

func TestBrowserAlertLoadRepairsUTCTimeFromAlertID(t *testing.T) {
	dir := t.TempDir()
	cameraPath := filepath.Join(dir, "camera_devices.json")
	utcTime := time.Date(2026, 12, 10, 10, 34, 38, 123000000, time.UTC)
	alertID := strconv.FormatInt(utcTime.UnixNano(), 36)
	stored := browserAlertFile{
		Version: browserAlertFileVersion,
		Alerts: map[string][]browserAlert{
			"camera-1": {
				{
					ID:   alertID,
					Time: utcTime.Format("2006-01-02 15:04:05"),
					Type: "人员闯入",
					Snap: "browser/camera-1-" + alertID + ".jpg",
				},
			},
		},
	}
	data, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "browser_alerts.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	store := newBrowserAlertStore(cameraPath)
	alerts := store.list("camera-1")
	if len(alerts) != 1 {
		t.Fatalf("alerts = %#v", alerts)
	}
	if alerts[0].Time != "2026-12-10 18:34:38" {
		t.Fatalf("alert time = %q, want China local time", alerts[0].Time)
	}
}

func TestBrowserAlertKeepsMoreThanOneHundredRecords(t *testing.T) {
	dir := t.TempDir()
	cameraPath := filepath.Join(dir, "camera_devices.json")
	alerts := make([]browserAlert, 150)
	for index := range alerts {
		alerts[index] = browserAlert{
			ID:    strconv.Itoa(index + 1),
			Time:  "2026-12-10 18:00:00",
			Type:  "人员闯入",
			Snap:  "browser/camera-1-test.jpg",
			Count: 1,
		}
	}
	stored := browserAlertFile{Version: browserAlertFileVersion, Alerts: map[string][]browserAlert{"camera-1": alerts}}
	data, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "browser_alerts.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	store := newBrowserAlertStore(cameraPath)
	store.lastAlert["camera-1"] = time.Time{}
	image := []byte{0xff, 0xd8, 0xff, 0xd9}
	if _, err := store.record("camera-1", "cpu", 1, image); err != nil {
		t.Fatal(err)
	}
	if got := len(store.list("camera-1")); got != 151 {
		t.Fatalf("retained alerts = %d, want all 151", got)
	}
}
