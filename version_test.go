package main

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
	versionHandler(path).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"versionName":"1.18.0"`) {
		t.Fatalf("body = %s", response.Body.String())
	}
}
