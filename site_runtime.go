package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const siteRuntimeFileVersion = 1

var siteStartupLogPattern = regexp.MustCompile(`(?m)^(\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2}).*农家禽监控网站已启动`)

type siteRuntimeFile struct {
	Version   int    `json:"version"`
	StartedAt string `json:"started_at"`
}

type siteRuntimeInfo struct {
	StartedAt      string `json:"started_at"`
	ServerTime     string `json:"server_time"`
	ElapsedSeconds int64  `json:"elapsed_seconds"`
}

type siteRuntimeStore struct {
	mu      sync.RWMutex
	path    string
	started time.Time
}

func newSiteRuntimeStore(path string, detected time.Time) (*siteRuntimeStore, error) {
	store := &siteRuntimeStore{path: path}
	now := time.Now().In(farmHomeLocation)
	if loaded, ok := loadSiteRuntimeStart(path); ok {
		store.started = loaded
		return store, nil
	}
	if detected.IsZero() || detected.After(now) {
		detected = now
	}
	store.started = detected.In(farmHomeLocation).Truncate(time.Second)
	if err := store.saveLocked(); err != nil {
		return nil, err
	}
	return store, nil
}

func loadSiteRuntimeStart(path string) (time.Time, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, false
	}
	var stored siteRuntimeFile
	if err := json.Unmarshal(data, &stored); err != nil || stored.Version != siteRuntimeFileVersion {
		return time.Time{}, false
	}
	started, err := time.Parse(time.RFC3339, stored.StartedAt)
	if err != nil {
		return time.Time{}, false
	}
	return started.In(farmHomeLocation), true
}

func (s *siteRuntimeStore) saveLocked() error {
	if strings.TrimSpace(s.path) == "" {
		return nil
	}
	data, err := json.MarshalIndent(siteRuntimeFile{
		Version:   siteRuntimeFileVersion,
		StartedAt: s.started.Format(time.RFC3339),
	}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(s.path), ".site-runtime-*.tmp")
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

func (s *siteRuntimeStore) info(now time.Time) siteRuntimeInfo {
	s.mu.RLock()
	started := s.started
	s.mu.RUnlock()
	now = now.In(farmHomeLocation)
	elapsed := now.Sub(started)
	if elapsed < 0 {
		elapsed = 0
	}
	return siteRuntimeInfo{
		StartedAt:      started.Format(time.RFC3339),
		ServerTime:     now.Format(time.RFC3339),
		ElapsedSeconds: int64(elapsed / time.Second),
	}
}

func (s *siteRuntimeStore) startedAt() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.started
}

func (s *siteRuntimeStore) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		methodNotAllowed(w, http.MethodGet+", "+http.MethodHead)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_ = json.NewEncoder(w).Encode(s.info(time.Now()))
}

func resolveInitialSiteStart(now time.Time) time.Time {
	if raw := strings.TrimSpace(os.Getenv("FARMHOME_SITE_STARTED_AT")); raw != "" {
		if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
			return parsed.In(farmHomeLocation)
		}
	}
	return discoverSiteStartedAt(
		now,
		[]string{
			filepath.Join("build", "farmguard.log"),
			filepath.Join("build", "farmguard-runtime.log"),
			"farmguard.log",
		},
	)
}

func discoverSiteStartedAt(now time.Time, candidates []string) time.Time {
	var earliest time.Time
	for _, path := range candidates {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for _, match := range siteStartupLogPattern.FindAllStringSubmatch(string(data), -1) {
			started, err := time.ParseInLocation("2006/01/02 15:04:05", match[1], farmHomeLocation)
			if err != nil {
				continue
			}
			if earliest.IsZero() || started.Before(earliest) {
				earliest = started
			}
		}
	}
	if earliest.IsZero() || earliest.After(now.In(farmHomeLocation)) {
		return time.Time{}
	}
	return earliest
}
