package farmhome

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultHugoAPIBaseURL   = "https://yuoek.icu"
	hugoAPIResponseMaxBytes = 1 << 20
	hugoAPIRequestTimeout   = 8 * time.Second
)

var hugoAPIHTTPClient = &http.Client{Timeout: hugoAPIRequestTimeout}

func hugoAPIEndpoint(baseURL, route string) (string, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("Hugo API 基础地址无效: %q", baseURL)
	}
	if !strings.HasPrefix(route, "/") {
		route = "/" + route
	}
	return baseURL + route, nil
}

func fetchHugoAPIJSON(ctx context.Context, endpoint string, target any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "FarmHome-Go/1.0")

	response, err := hugoAPIHTTPClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	body, err := io.ReadAll(io.LimitReader(response.Body, hugoAPIResponseMaxBytes+1))
	if err != nil {
		return err
	}
	if len(body) > hugoAPIResponseMaxBytes {
		return errors.New("Hugo API 响应过大")
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("Hugo API 返回 HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, target); err != nil {
		return fmt.Errorf("解析 Hugo API 响应失败: %w", err)
	}
	if !bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
		return errors.New("Hugo API 未返回 JSON 对象")
	}
	return nil
}

func validateRemoteVersion(release versionRelease) (versionRelease, error) {
	release.VersionName = strings.TrimLeft(strings.TrimSpace(release.VersionName), "vV")
	release.PublishedAt = strings.TrimSpace(release.PublishedAt)
	release.DownloadURL = strings.TrimSpace(release.DownloadURL)
	if release.VersionName == "" {
		return versionRelease{}, errors.New("Hugo 版本接口缺少 versionName")
	}
	if release.VersionCode < 0 {
		return versionRelease{}, errors.New("Hugo 版本接口的 versionCode 无效")
	}
	return release, nil
}

func validateRemoteNews(item newsItem) (newsItem, error) {
	item.Title = strings.TrimSpace(item.Title)
	item.Subtitle = strings.TrimSpace(item.Subtitle)
	item.News = strings.TrimSpace(item.News)
	item.Subnews = strings.TrimSpace(item.Subnews)
	item.PublishedAt = strings.TrimSpace(item.PublishedAt)
	if item.Title == "" {
		return newsItem{}, errors.New("Hugo 农棚动态接口缺少 title")
	}
	if item.Subtitle == "" {
		return newsItem{}, errors.New("Hugo 农棚动态接口缺少 subtitle")
	}
	return item, nil
}
