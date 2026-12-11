package farmhome

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseVersionMarkdown(t *testing.T) {
	raw := `---
title: FarmHome 版本信息
date: 2026-12-09T00:54:00+08:00
---

{{< version code="29" name="v1.18.0" download="https://example.com/app.apk" >}}
- 第一项更新
- 第二项更新
{{< /version >}}
`
	release, err := parseVersionMarkdown(raw)
	if err != nil {
		t.Fatal(err)
	}
	if release.VersionCode != 29 || release.VersionName != "1.18.0" {
		t.Fatalf("unexpected version: %#v", release)
	}
	if release.Changelog != "第一项更新\n第二项更新" {
		t.Fatalf("unexpected changelog: %q", release.Changelog)
	}
	if release.PublishedAt != "2026-12-09T00:54:00+08:00" {
		t.Fatalf("unexpected date: %q", release.PublishedAt)
	}
}

func TestVersionHandlerServesPublicJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.md")
	raw := `---
title: FarmHome 版本信息
date: 2026-12-09T00:54:00+08:00
---
{{< version code="29" name="1.18.0" >}}
更新内容
{{< /version >}}
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/version", nil)
	response := httptest.NewRecorder()
	versionHandler(path, "").ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"versionName":"1.18.0"`) {
		t.Fatalf("body = %s", response.Body.String())
	}
}

func TestVersionHandlerPrefersHugoAPI(t *testing.T) {
	hugo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/farmhome/version/" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("Accept = %q", r.Header.Get("Accept"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"versionCode": 30,
			"versionName": "v1.19.0",
			"publishedAt": "2026-12-11T12:00:00+08:00",
			"downloadUrl": "",
			"changelog": "来自 Hugo API"
		}`))
	}))
	defer hugo.Close()

	path := filepath.Join(t.TempDir(), "index.md")
	raw := `---
title: local
date: 2026-12-10T00:00:00+08:00
---
{{< version code="1" name="1.0.0" >}}
本地内容
{{< /version >}}
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/version", nil)
	response := httptest.NewRecorder()
	versionHandler(path, hugo.URL+"/api/farmhome/version/").ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"versionName":"1.19.0"`) ||
		!strings.Contains(response.Body.String(), `"changelog":"来自 Hugo API"`) {
		t.Fatalf("body = %s", response.Body.String())
	}
}

func TestVersionHandlerFallsBackToLocalMarkdown(t *testing.T) {
	hugo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
	}))
	defer hugo.Close()

	path := filepath.Join(t.TempDir(), "index.md")
	raw := `---
title: local
date: 2026-12-10T00:00:00+08:00
---
{{< version code="29" name="1.18.0" >}}
本地回退内容
{{< /version >}}
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/version", nil)
	response := httptest.NewRecorder()
	versionHandler(path, hugo.URL).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"versionName":"1.18.0"`) {
		t.Fatalf("body = %s", response.Body.String())
	}
}
