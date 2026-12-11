package farmhome

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	browserAlertFileVersion = 1
	maxBrowserAlertSize     = 6 << 20
	browserAlertCooldown    = 5 * time.Second
)

type browserAlert struct {
	ID     string `json:"id"`
	Time   string `json:"time"`
	Type   string `json:"type"`
	Snap   string `json:"snap"`
	Count  int    `json:"count"`
	Engine string `json:"engine,omitempty"`
}

type browserAlertFile struct {
	Version int                       `json:"version"`
	Alerts  map[string][]browserAlert `json:"alerts"`
}

type browserAlertStore struct {
	mu          sync.Mutex
	path        string
	snapshotDir string
	alerts      map[string][]browserAlert
	lastAlert   map[string]time.Time
}

func newBrowserAlertStore(cameraPath string) *browserAlertStore {
	store := &browserAlertStore{
		alerts:    make(map[string][]browserAlert),
		lastAlert: make(map[string]time.Time),
	}
	if strings.TrimSpace(cameraPath) == "" {
		return store
	}
	dir := filepath.Dir(cameraPath)
	store.path = filepath.Join(dir, "browser_alerts.json")
	store.snapshotDir = filepath.Join(dir, "browser_alert_snaps")
	_ = store.load()
	return store
}

func (s *cameraStore) browserAlertStore() *browserAlertStore {
	s.alertOnce.Do(func() {
		s.browserAlerts = newBrowserAlertStore(s.path)
	})
	return s.browserAlerts
}

func (s *browserAlertStore) load() error {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	var stored browserAlertFile
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	if stored.Version != browserAlertFileVersion {
		return errors.New("unsupported browser alert file version")
	}
	migrated := false
	for cameraID, alerts := range stored.Alerts {
		for index := range alerts {
			if corrected, ok := browserAlertTimeFromID(alerts[index].ID); ok && alerts[index].Time != corrected {
				alerts[index].Time = corrected
				migrated = true
			}
		}
		s.alerts[cameraID] = alerts
	}
	if migrated {
		_ = s.saveLocked()
	}
	return nil
}

func (s *browserAlertStore) saveLocked() error {
	if s.path == "" {
		return nil
	}
	data, err := json.MarshalIndent(browserAlertFile{
		Version: browserAlertFileVersion,
		Alerts:  s.alerts,
	}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(s.path), ".browser-alerts-*.tmp")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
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
	return os.Rename(name, s.path)
}

func (s *browserAlertStore) list(cameraID string) []browserAlert {
	s.mu.Lock()
	defer s.mu.Unlock()
	alerts := s.alerts[cameraID]
	result := make([]browserAlert, len(alerts))
	copy(result, alerts)
	return result
}

func (s *browserAlertStore) record(cameraID, engine string, count int, image []byte) (browserAlert, error) {
	if len(image) < 4 || image[0] != 0xff || image[1] != 0xd8 {
		return browserAlert{}, errors.New("截图不是有效的 JPEG")
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if last := s.lastAlert[cameraID]; !last.IsZero() && now.Sub(last) < browserAlertCooldown {
		if alerts := s.alerts[cameraID]; len(alerts) > 0 {
			return alerts[0], nil
		}
	}
	alertID := strconv.FormatInt(now.UnixNano(), 36)
	alertTime, _ := browserAlertTimeFromID(alertID)
	filename := safeAlertFilePart(cameraID) + "-" + alertID + ".jpg"
	snap := "browser/" + filename
	if s.snapshotDir != "" {
		if err := os.MkdirAll(s.snapshotDir, 0o700); err != nil {
			return browserAlert{}, err
		}
		path := filepath.Join(s.snapshotDir, filename)
		if err := os.WriteFile(path, image, 0o600); err != nil {
			return browserAlert{}, err
		}
	}
	engine = normalizeInferenceEngine(engine)
	if engine == "" {
		engine = "none"
	}
	alert := browserAlert{
		ID:     alertID,
		Time:   alertTime,
		Type:   "人员闯入",
		Snap:   snap,
		Count:  count,
		Engine: engine,
	}
	alerts := append([]browserAlert{alert}, s.alerts[cameraID]...)
	s.alerts[cameraID] = alerts
	s.lastAlert[cameraID] = now
	if err := s.saveLocked(); err != nil {
		return browserAlert{}, err
	}
	return alert, nil
}

func (s *browserAlertStore) snapshotPath(snap string) (string, bool) {
	if s.snapshotDir == "" || !strings.HasPrefix(snap, "browser/") {
		return "", false
	}
	name := strings.TrimPrefix(snap, "browser/")
	if name == "" || filepath.Base(name) != name {
		return "", false
	}
	return filepath.Join(s.snapshotDir, name), true
}

func browserAlertTimeFromID(alertID string) (string, bool) {
	nanoseconds, err := strconv.ParseInt(strings.TrimSpace(alertID), 36, 64)
	if err != nil || nanoseconds <= 0 {
		return "", false
	}
	return time.Unix(0, nanoseconds).In(farmHomeLocation).Format("2006-01-02 15:04:05"), true
}

func safeAlertFilePart(value string) string {
	var builder strings.Builder
	for _, char := range value {
		if unicode.IsLetter(char) || unicode.IsDigit(char) || char == '-' || char == '_' {
			builder.WriteRune(char)
		}
	}
	if builder.Len() == 0 {
		return "camera"
	}
	return builder.String()
}

func (s *cameraStore) handleBrowserAlert(w http.ResponseWriter, r *http.Request, camera cameraDevice) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBrowserAlertSize))
	if err != nil {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "告警截图过大")
		return
	}
	count, _ := strconv.Atoi(r.URL.Query().Get("count"))
	if count < 1 {
		count = 1
	}
	engine := normalizeInferenceEngine(r.URL.Query().Get("engine"))
	alert, err := s.browserAlertStore().record(camera.ID, engine, count, body)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("保存告警截图失败: %v", err))
		return
	}
	writeJSON(w, http.StatusCreated, alert)
}

func (s *cameraStore) writeBrowserAlerts(w http.ResponseWriter, camera cameraDevice) {
	writeJSON(w, http.StatusOK, s.browserAlertStore().list(camera.ID))
}

func (s *cameraStore) serveBrowserAlertSnapshot(w http.ResponseWriter, snap string) bool {
	path, ok := s.browserAlertStore().snapshotPath(snap)
	if !ok {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "private, max-age=300")
	_, _ = w.Write(data)
	return true
}
