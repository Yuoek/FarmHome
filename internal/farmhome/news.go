package farmhome

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"regexp"
	"strings"
)

var newsShortcodePattern = regexp.MustCompile(`(?s)\{\{<\s*news\b([^>]*)>\}\}(.*?)\{\{<\s*/news\s*>\}\}`)

type newsItem struct {
	Title       string `json:"title"`
	Subtitle    string `json:"subtitle"`
	News        string `json:"news"`
	Subnews     string `json:"subnews"`
	PublishedAt string `json:"publishedAt"`
}

func parseNewsMarkdown(raw string) (newsItem, error) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return newsItem{}, errors.New("动态文件缺少 front matter")
	}
	frontEnd := strings.Index(normalized[4:], "\n---\n")
	if frontEnd < 0 {
		return newsItem{}, errors.New("动态文件 front matter 未闭合")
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
		front[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}

	match := newsShortcodePattern.FindStringSubmatch(body)
	if len(match) != 3 {
		return newsItem{}, errors.New("正文缺少 news shortcode")
	}
	attributes := make(map[string]string)
	for _, attr := range versionAttributePattern.FindAllStringSubmatch(match[1], -1) {
		attributes[attr[1]] = strings.TrimSpace(attr[2])
	}
	title := strings.TrimSpace(attributes["title"])
	subtitle := strings.Join(strings.Fields(attributes["subtitle"]), " ")
	subnews := strings.Join(strings.Fields(attributes["subnews"]), " ")
	if title == "" {
		return newsItem{}, errors.New("news shortcode 缺少 title")
	}
	if subtitle == "" {
		return newsItem{}, errors.New("news shortcode 缺少 subtitle")
	}
	newsContent := strings.TrimSpace(match[2])
	newsContent = strings.Join(strings.Fields(newsContent), " ")
	return newsItem{
		Title:       title,
		Subtitle:    subtitle,
		News:        newsContent,
		Subnews:     subnews,
		PublishedAt: front["date"],
	}, nil
}

func loadNewsItem(path string) (newsItem, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return newsItem{}, err
	}
	return parseNewsMarkdown(string(data))
}

func newsHandler(path, hugoAPIURL string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			methodNotAllowed(w, http.MethodGet+", "+http.MethodHead)
			return
		}
		var item newsItem
		var err error
		if hugoAPIURL != "" {
			ctx, cancel := context.WithTimeout(r.Context(), hugoAPIRequestTimeout)
			err = fetchHugoAPIJSON(ctx, hugoAPIURL, &item)
			cancel()
			if err == nil {
				item, err = validateRemoteNews(item)
			}
			if err != nil {
				log.Printf("获取 Hugo 农棚动态接口失败，回退本地 Markdown (%s): %v", hugoAPIURL, err)
			}
		}
		if err != nil || hugoAPIURL == "" {
			item, err = loadNewsItem(path)
		}
		if err != nil {
			w.Header().Set("Cache-Control", "no-store")
			writeJSONError(w, http.StatusServiceUnavailable, "农棚动态暂时不可用: "+err.Error())
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_ = json.NewEncoder(w).Encode(item)
	}
}
