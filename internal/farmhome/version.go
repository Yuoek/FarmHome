package farmhome

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
)

var (
	versionShortcodePattern = regexp.MustCompile(`(?s)\{\{<\s*version\b([^>]*)>\}\}(.*?)\{\{<\s*/version\s*>\}\}`)
	versionAttributePattern = regexp.MustCompile(`([A-Za-z][A-Za-z0-9_-]*)\s*=\s*"([^"]*)"`)
	markdownBulletPattern   = regexp.MustCompile(`^\s*[-*]\s+`)
)

type versionRelease struct {
	VersionCode int    `json:"versionCode"`
	VersionName string `json:"versionName"`
	PublishedAt string `json:"publishedAt"`
	DownloadURL string `json:"downloadUrl"`
	Changelog   string `json:"changelog"`
}

func parseVersionMarkdown(raw string) (versionRelease, error) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return versionRelease{}, errors.New("版本文件缺少 front matter")
	}
	frontEnd := strings.Index(normalized[4:], "\n---\n")
	if frontEnd < 0 {
		return versionRelease{}, errors.New("版本文件 front matter 未闭合")
	}
	frontEnd += 4
	frontMatter := normalized[4:frontEnd]
	body := normalized[frontEnd+5:]

	front := make(map[string]string)
	for _, line := range strings.Split(frontMatter, "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		front[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"'`)
	}
	match := versionShortcodePattern.FindStringSubmatch(body)
	if len(match) != 3 {
		return versionRelease{}, errors.New("正文缺少 version shortcode")
	}

	attributes := make(map[string]string)
	for _, attr := range versionAttributePattern.FindAllStringSubmatch(match[1], -1) {
		attributes[attr[1]] = strings.TrimSpace(attr[2])
	}
	versionName := strings.TrimLeft(strings.TrimSpace(attributes["name"]), "vV")
	if versionName == "" {
		return versionRelease{}, errors.New("version shortcode 缺少 name")
	}
	versionCode := 0
	if rawCode := strings.TrimSpace(attributes["code"]); rawCode != "" {
		parsed, err := strconv.Atoi(rawCode)
		if err != nil || parsed < 0 {
			return versionRelease{}, errors.New("version shortcode 的 code 无效")
		}
		versionCode = parsed
	}

	notes := strings.Split(strings.TrimSpace(match[2]), "\n")
	for index, line := range notes {
		line = strings.TrimSpace(markdownBulletPattern.ReplaceAllString(line, ""))
		notes[index] = line
	}
	changelog := strings.TrimSpace(strings.Join(notes, "\n"))
	return versionRelease{
		VersionCode: versionCode,
		VersionName: versionName,
		PublishedAt: front["date"],
		DownloadURL: strings.TrimSpace(attributes["download"]),
		Changelog:   changelog,
	}, nil
}

func loadVersionRelease(path string) (versionRelease, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return versionRelease{}, err
	}
	return parseVersionMarkdown(string(data))
}

func versionHandler(path, hugoAPIURL string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			methodNotAllowed(w, http.MethodGet+", "+http.MethodHead)
			return
		}
		var release versionRelease
		var err error
		if hugoAPIURL != "" {
			ctx, cancel := context.WithTimeout(r.Context(), hugoAPIRequestTimeout)
			err = fetchHugoAPIJSON(ctx, hugoAPIURL, &release)
			cancel()
			if err == nil {
				release, err = validateRemoteVersion(release)
			}
			if err != nil {
				log.Printf("获取 Hugo 版本接口失败，回退本地 Markdown (%s): %v", hugoAPIURL, err)
			}
		}
		if err != nil || hugoAPIURL == "" {
			release, err = loadVersionRelease(path)
		}
		if err != nil {
			w.Header().Set("Cache-Control", "no-store")
			writeJSONError(w, http.StatusServiceUnavailable, "版本信息暂时不可用: "+err.Error())
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_ = json.NewEncoder(w).Encode(release)
	}
}
