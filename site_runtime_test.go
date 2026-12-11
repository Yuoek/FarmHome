package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSiteRuntimePersistsAcrossReloadsAndCountsAcrossMidnight(t *testing.T) {
	path := filepath.Join(t.TempDir(), "site_runtime.json")
	started := time.Date(2026, 12, 8, 17, 21, 52, 0, farmHomeLocation)
	store, err := newSiteRuntimeStore(path, started)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 10, 18, 40, 0, 0, farmHomeLocation)
	info := store.info(now)
	wantSeconds := int64((now.Sub(started)) / time.Second)
	if info.ElapsedSeconds != wantSeconds {
		t.Fatalf("elapsed = %d, want %d", info.ElapsedSeconds, wantSeconds)
	}
	if info.StartedAt != "2026-12-08T17:21:52+08:00" {
		t.Fatalf("started_at = %q", info.StartedAt)
	}

	reloaded, err := newSiteRuntimeStore(path, now.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.startedAt(); !got.Equal(started) {
		t.Fatalf("reloaded start = %s, want %s", got, started)
	}
}

func TestDiscoverSiteStartedAtUsesEarliestStartupLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "farmguard.log")
	logData := strings.Join([]string{
		"2026/12/08 17:21:52 农家禽监控网站已启动: http://127.0.0.1:8091",
		"2026/12/10 10:22:10 农家禽监控网站已启动: http://127.0.0.1:8091",
		"unrelated line",
	}, "\n")
	if err := os.WriteFile(path, []byte(logData), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 10, 18, 40, 0, 0, farmHomeLocation)
	started := discoverSiteStartedAt(now, []string{path})
	want := time.Date(2026, 12, 8, 17, 21, 52, 0, farmHomeLocation)
	if !started.Equal(want) {
		t.Fatalf("started = %s, want %s", started, want)
	}
}

func TestSiteRuntimeHandlerReturnsPersistentElapsedSeconds(t *testing.T) {
	store := &siteRuntimeStore{
		started: time.Date(2026, 12, 8, 17, 21, 52, 0, farmHomeLocation),
	}
	response := httptest.NewRecorder()
	store.handle(response, httptest.NewRequest(http.MethodGet, "/api/site-runtime", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("cache control = %q", response.Header().Get("Cache-Control"))
	}
	var info siteRuntimeInfo
	if err := json.NewDecoder(response.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	if info.StartedAt != "2026-12-08T17:21:52+08:00" || info.ElapsedSeconds <= 0 {
		t.Fatalf("unexpected info: %#v", info)
	}
}
