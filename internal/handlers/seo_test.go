package handlers

import (
	"encoding/xml"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"zhulink/internal/db"
	"zhulink/internal/models"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestBuildSitemapStaticXML(t *testing.T) {
	nodes := []models.Node{
		{ID: 1, Name: "技术"},
		{ID: 2, Name: "空节点"},
	}
	lastmod := map[uint]string{
		1: "2026-12-15",
	}

	raw := buildSitemapStaticXML("https://zhulink.vip", "2026-12-15", nodes, lastmod)

	var urlset struct {
		URLs []struct {
			Loc     string `xml:"loc"`
			Lastmod string `xml:"lastmod"`
		} `xml:"url"`
	}
	if err := xml.Unmarshal([]byte(raw), &urlset); err != nil {
		t.Fatalf("sitemap-static XML 解析失败: %v\n%s", err, raw)
	}

	locs := make(map[string]bool, len(urlset.URLs))
	for _, u := range urlset.URLs {
		locs[u.Loc] = true
		if strings.Contains(u.Loc, "/archive") || strings.Contains(u.Loc, "/top") {
			t.Errorf("归档和周榜不应出现在 sitemap-static.xml 中: %s", u.Loc)
		}
	}

	want := []string{
		"https://zhulink.vip/",
		"https://zhulink.vip/new",
		"https://zhulink.vip/nodes",
		"https://zhulink.vip/t/%E6%8A%80%E6%9C%AF",
		"https://zhulink.vip/about",
		"https://zhulink.vip/privacy",
	}
	for _, u := range want {
		if !locs[u] {
			t.Errorf("sitemap-static.xml 缺少 %s", u)
		}
	}
	if locs["https://zhulink.vip/t/%E7%A9%BA%E8%8A%82%E7%82%B9"] {
		t.Errorf("无可用文章的空节点不应进入 sitemap-static.xml")
	}
}

func TestBuildSitemapIndexAndPostsXML(t *testing.T) {
	idxRaw := buildSitemapIndexXML("https://zhulink.vip", "2026-12-15", 45001)
	var idx struct {
		Sitemaps []struct {
			Loc string `xml:"loc"`
		} `xml:"sitemap"`
	}
	if err := xml.Unmarshal([]byte(idxRaw), &idx); err != nil {
		t.Fatalf("sitemap index 解析失败: %v", err)
	}
	if len(idx.Sitemaps) != 3 {
		t.Fatalf("期望 3 个子 sitemap（static + 2 页 posts），得到 %d", len(idx.Sitemaps))
	}

	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	posts := []models.Post{
		{Pid: "fresh111", CreatedAt: now.Add(-24 * time.Hour), UpdatedAt: now},
		{Pid: "month222", CreatedAt: now.Add(-15 * 24 * time.Hour), UpdatedAt: now.Add(-2 * 24 * time.Hour)},
		{Pid: "older333", CreatedAt: now.Add(-60 * 24 * time.Hour), UpdatedAt: now.Add(-30 * 24 * time.Hour)},
	}
	postsRaw := buildSitemapPostsXML("https://zhulink.vip", posts, now)
	var urlset struct {
		URLs []struct {
			Loc      string `xml:"loc"`
			Priority string `xml:"priority"`
		} `xml:"url"`
	}
	if err := xml.Unmarshal([]byte(postsRaw), &urlset); err != nil {
		t.Fatalf("sitemap posts 解析失败: %v", err)
	}
	if len(urlset.URLs) != 3 || urlset.URLs[0].Priority != "0.8" || urlset.URLs[1].Priority != "0.7" || urlset.URLs[2].Priority != "0.6" {
		t.Errorf("帖子 sitemap 优先级不符合预期: %+v", urlset.URLs)
	}
}

func TestCachedXMLResponseAndInvalidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	InvalidateSEOCache()

	calls := 0
	build := func() (string, error) {
		calls++
		return "<xml>v" + string(rune('0'+calls)) + "</xml>", nil
	}

	do := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		cachedXMLResponse(c, "https://zhulink.vip", "test:key", "application/xml; charset=utf-8", build)
		return w
	}

	w1 := do()
	w2 := do()
	if calls != 1 || w1.Body.String() != "<xml>v1</xml>" || w2.Body.String() != "<xml>v1</xml>" {
		t.Fatalf("期望命中缓存只构建 1 次: calls=%d w1=%q w2=%q", calls, w1.Body.String(), w2.Body.String())
	}
	if got := w2.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	if got := w2.Header().Get("Netlify-CDN-Cache-Control"); got != "private, no-store" {
		t.Errorf("Netlify-CDN-Cache-Control = %q", got)
	}

	InvalidateSEOCache()
	w3 := do()
	if calls != 2 || w3.Body.String() != "<xml>v2</xml>" {
		t.Fatalf("失效后应重新构建: calls=%d body=%q", calls, w3.Body.String())
	}
}

func TestXMLFailureAndRecovery(t *testing.T) {
	InvalidateSEOCache()
	t.Cleanup(InvalidateSEOCache)
	calls := 0
	build := func() (string, error) {
		calls++
		if calls == 1 {
			return "partial", errors.New("db unavailable")
		}
		return "<ok/>", nil
	}
	for i, want := range []int{503, 200, 200} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Header("Set-Cookie", "test=1")
		cachedXMLResponse(c, "https://example.test", "feed", "application/rss+xml", build)
		if w.Code != want || (want == 200 && w.Body.String() != "<ok/>") || strings.Contains(w.Body.String(), "partial") {
			t.Fatalf("request %d: %d %q", i, w.Code, w.Body.String())
		}
		checkNoStore(t, w)
	}
	if calls != 2 {
		t.Errorf("build called %d times", calls)
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Header("Set-Cookie", "test=1")
	NewSEOHandler().RobotsTxt(c)
	checkNoStore(t, w)
}

func checkNoStore(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	for _, name := range []string{"Cache-Control", "Netlify-CDN-Cache-Control"} {
		if got := w.Result().Header.Get(name); got != "private, no-store" {
			t.Errorf("%s = %q", name, got)
		}
	}
}

// 直接让 GORM 查询失败，验证每个实际入口都能将错误传给缓存层，下一次继续查询。
func TestSEOQueryFailures(t *testing.T) {
	d, err := gorm.Open(postgres.Open("host=localhost dbname=test"), &gorm.Config{DisableAutomaticPing: true, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := d.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	old := db.DB
	db.DB = d
	defer func() { db.DB = old; InvalidateSEOCache() }()
	attempts := 0
	if err := d.Callback().Query().Before("gorm:query").Register("test:fail", func(tx *gorm.DB) {
		attempts++
		tx.AddError(errors.New("simulated failure"))
	}); err != nil {
		t.Fatal(err)
	}
	h := NewSEOHandler()
	r := gin.New()
	r.GET("/sitemap.xml", h.SitemapIndex)
	r.GET("/sitemap-static.xml", h.SitemapStaticXML)
	r.GET("/sitemap-posts/:page", h.SitemapPostsXML)
	r.GET("/feed.xml", h.RSSFeed)
	InvalidateSEOCache()
	for _, path := range []string{"/sitemap.xml", "/sitemap-static.xml", "/sitemap-posts/1.xml", "/sitemap-posts/2.xml", "/feed.xml"} {
		for range 2 {
			w := httptest.NewRecorder()
			before := attempts
			r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
			if w.Code != 503 || attempts != before+1 {
				t.Errorf("%s status=%d attempts=%d", path, w.Code, attempts-before)
			}
			checkNoStore(t, w)
		}
	}
	for _, page := range []string{"0", "-1", "bad", "9223372036854775807"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/sitemap-posts/"+page+".xml", nil))
		if w.Code != 404 {
			t.Errorf("page %s status=%d", page, w.Code)
		}
		checkNoStore(t, w)
	}
}

func TestXMLInvalidationDuringBuild(t *testing.T) {
	InvalidateSEOCache()
	t.Cleanup(InvalidateSEOCache)
	request := func(build func() (string, error)) string {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		cachedXMLResponse(c, "https://example.test", "race", "application/xml", build)
		return w.Body.String()
	}
	started, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		request(func() (string, error) { close(started); <-release; return "old", nil })
	}()
	<-started
	InvalidateSEOCache()
	fresh := request(func() (string, error) { return "fresh", nil })
	close(release)
	<-done
	got := request(func() (string, error) { return "miss", nil })
	if fresh != "fresh" || got != "fresh" {
		t.Errorf("失效后取到旧版本: %q, %q", fresh, got)
	}
}

func TestPostInvalidationRemovesReferences(t *testing.T) {
	defer detailCache.Purge()
	defer InvalidateSEOCache()
	_, _, version := detailCache.Get("target")
	post := models.Post{Pid: "target"}
	for pid, data := range map[string]gin.H{
		"target": {}, "a": {"PrevPost": post}, "b": {"NextPost": post},
		"c": {"RelatedPosts": []models.Post{post}}, "unrelated": {},
	} {
		detailCache.SetIfCurrent(pid, data, version)
	}
	_, _, v := seoCache.Get("feed")
	seoCache.SetIfCurrent("feed", "stale", v)
	weekTopCache.page = WeekPage{Posts: []models.Post{post}}
	defer func() { weekTopCache.page = WeekPage{} }()
	weekTopCache.expires = time.Now().Add(time.Hour)
	monthCache.expires = time.Now().Add(time.Hour)
	invalidatePublishedPost("target")
	detailCache.SetIfCurrent("target", gin.H{}, version)
	for _, pid := range []string{"target", "a", "b", "c", "unrelated"} {
		if _, hit, _ := detailCache.Get(pid); hit != (pid == "unrelated") {
			t.Errorf("pid=%s hit=%t", pid, hit)
		}
	}
	if _, hit, _ := seoCache.Get("feed"); hit || !weekTopCache.expires.IsZero() || !monthCache.expires.IsZero() {
		t.Error("聚合内容缓存仍然有效")
	}
}
