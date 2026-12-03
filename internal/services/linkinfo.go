package services

import (
	"context"
	"errors"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// 发帖时粘贴链接后自动读取网页标题。地址来自用户，必须走 safeDialer 防止 SSRF（跳转后的每一跳也会重新检查）
var linkClient = &http.Client{
	Timeout: 5 * time.Second,
	Transport: &http.Transport{
		Proxy:                 nil,
		DialContext:           safeDialer.DialContext,
		TLSHandshakeTimeout:   4 * time.Second,
		ResponseHeaderTimeout: 4 * time.Second,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("跳转次数太多")
		}
		return nil
	},
}

var (
	ogTitleRe   = regexp.MustCompile(`(?is)<meta[^>]+property=["']og:title["'][^>]+content=["']([^"']+)["']`)
	ogTitleRe2  = regexp.MustCompile(`(?is)<meta[^>]+content=["']([^"']+)["'][^>]+property=["']og:title["']`)
	titleTagRe  = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	spaceRe     = regexp.MustCompile(`\s+`)
	maxTitleLen = 200
)

// FetchPageTitle 读取网页标题：优先 og:title，其次 <title>。只读前 256 KB；非 UTF-8 页面不猜编码，返回空串让用户自己填
func FetchPageTitle(ctx context.Context, rawURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; LinkPreview/1.0)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.6")
	resp, err := linkClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if !strings.Contains(ct, "html") {
		return "", nil
	}
	if i := strings.Index(ct, "charset="); i >= 0 && !strings.Contains(ct[i:], "utf-8") && !strings.Contains(ct[i:], "utf8") {
		return "", nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return "", err
	}
	page := string(body)
	var title string
	for _, re := range []*regexp.Regexp{ogTitleRe, ogTitleRe2, titleTagRe} {
		if m := re.FindStringSubmatch(page); m != nil {
			title = m[1]
			break
		}
	}
	title = strings.TrimSpace(spaceRe.ReplaceAllString(html.UnescapeString(title), " "))
	if !utf8.ValidString(title) {
		return "", nil
	}
	if r := []rune(title); len(r) > maxTitleLen {
		title = string(r[:maxTitleLen])
	}
	return title, nil
}
