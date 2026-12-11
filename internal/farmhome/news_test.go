package farmhome

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseNewsMarkdown(t *testing.T) {
	raw := `---
title: FarmHome 农棚动态
date: 2026-12-09T03:20:00+08:00
---

{{< news title="我是小洛洛，与你相伴每一天 🐕。" subtitle="看清每一个异常瞬间。" subnews="原始 MJPEG 画面可自由缩放。" >}}
打开画面、切换设备、查看告警。
复杂的连接与识别，都安静地留在幕后。
{{< /news >}}
`
	item, err := parseNewsMarkdown(raw)
	if err != nil {
		t.Fatal(err)
	}
	if item.Title != "我是小洛洛，与你相伴每一天 🐕。" {
		t.Fatalf("unexpected title: %q", item.Title)
	}
	if item.Subtitle != "看清每一个异常瞬间。" {
		t.Fatalf("unexpected subtitle: %q", item.Subtitle)
	}
	if item.News != "打开画面、切换设备、查看告警。 复杂的连接与识别，都安静地留在幕后。" {
		t.Fatalf("unexpected news: %q", item.News)
	}
	if item.Subnews != "原始 MJPEG 画面可自由缩放。" {
		t.Fatalf("unexpected subnews: %q", item.Subnews)
	}
	if item.PublishedAt != "2026-12-09T03:20:00+08:00" {
		t.Fatalf("unexpected date: %q", item.PublishedAt)
	}
}

func TestNewsHandlerServesPublicJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.md")
	raw := `---
title: FarmHome 农棚动态
date: 2026-12-09T03:20:00+08:00
---
{{< news title="实时预览标题" subtitle="监控画面标题" subnews="监控画面副标题" >}}
最新动态
{{< /news >}}
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/news", nil)
	response := httptest.NewRecorder()
	newsHandler(path, "").ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"subtitle":"监控画面标题"`) {
		t.Fatalf("body = %s", response.Body.String())
	}
}

func TestNewsHandlerPrefersHugoAPI(t *testing.T) {
	hugo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/farmhome/news/" {
			t.Errorf("path = %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"title": "Hugo 实时标题",
			"subtitle": "Hugo 监控标题",
			"news": "来自根域名 API",
			"subnews": "Hugo 监控消息",
			"publishedAt": "2026-12-11T12:00:00+08:00"
		}`))
	}))
	defer hugo.Close()

	path := filepath.Join(t.TempDir(), "index.md")
	raw := `---
title: local
date: 2026-12-09T03:20:00+08:00
---
{{< news title="本地标题" subtitle="本地监控标题" >}}
本地内容
{{< /news >}}
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/news", nil)
	response := httptest.NewRecorder()
	newsHandler(path, hugo.URL+"/api/farmhome/news/").ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"title":"Hugo 实时标题"`) ||
		!strings.Contains(response.Body.String(), `"news":"来自根域名 API"`) {
		t.Fatalf("body = %s", response.Body.String())
	}
}
