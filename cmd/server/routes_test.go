package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"zhulink/internal/middleware"
	"zhulink/internal/router"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
)

// 未登录访客的请求不会查数据库，可以不连库验证路由和中间件的接线
func newTestEngine() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.SecurityHeaders())
	r.Use(middleware.BodyLimit(2<<20, "/api/upload", 12<<20))
	store := cookie.NewStore(bytes.Repeat([]byte{1}, 64), bytes.Repeat([]byte{2}, 32))
	store.Options(middleware.SessionCookieOptions(middleware.SessionIdleMaxAge))
	r.Use(sessions.Sessions("zhulink_session", store))
	r.HTMLRender = loadTemplates("./web/templates")
	router.RegisterRoutes(r)
	return r
}

func TestStateChangingRoutesAreNotGET(t *testing.T) {
	r := newTestEngine()
	do := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w
	}

	// 退出登录：GET 不存在，POST 才生效
	if w := do(http.MethodGet, "/logout"); w.Code != http.StatusNotFound {
		t.Errorf("GET /logout = %d，期望 404（帖子里的图片地址不能触发退出）", w.Code)
	}
	if w := do(http.MethodPost, "/logout"); w.Code != http.StatusFound || w.Header().Get("Location") != "/" {
		t.Errorf("POST /logout = %d -> %q，期望 302 到 /", w.Code, w.Header().Get("Location"))
	}

	// 管理员恢复帖子：GET、POST 都要登录
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if w := do(method, "/admin/post/abcdefgh/restore-ai-block"); w.Code != http.StatusFound || w.Header().Get("Location") != "/login" {
			t.Errorf("%s restore-ai-block 未登录 = %d -> %q，期望跳转登录", method, w.Code, w.Header().Get("Location"))
		}
	}

	// 已废弃的绑定回调地址不再存在
	if w := do(http.MethodGet, "/dashboard/settings/bind-google/callback"); w.Code != http.StatusNotFound {
		t.Errorf("旧的绑定回调 = %d，期望 404", w.Code)
	}

	// 安全头对错误页也生效
	w := do(http.MethodGet, "/no-such-page")
	if w.Code != http.StatusNotFound || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("X-Frame-Options") != "SAMEORIGIN" {
		t.Errorf("404 页缺少安全头: %d %v", w.Code, w.Header())
	}
}

// 单层路径（/favicon.ico、/llms.txt 等）不能被 IndexNow 验证文件路由吞掉，要走正常的 HTML 404 页
func TestSingleSegmentPathsUseNotFoundPage(t *testing.T) {
	r := newTestEngine()
	for _, path := range []string{"/favicon.ico", "/llms.txt", "/anything.txt"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusNotFound || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
			t.Errorf("GET %s = %d %s，期望 HTML 404 页", path, w.Code, w.Header().Get("Content-Type"))
		}
	}
}

// 所有 HTML 都可能含会话信息或侧栏帖子，详情页还需要回源统计阅读量。
func TestHTMLNeverShared(t *testing.T) {
	r := newTestEngine()
	for _, path := range []string{"/about", "/privacy", "/login", "/signup", "/no-such-page"} {
		for _, session := range []string{"", "some-session"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			if session != "" {
				req.AddCookie(&http.Cookie{Name: "zhulink_session", Value: session})
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			want := http.StatusOK
			if path == "/no-such-page" {
				want = http.StatusNotFound
			}
			if w.Code != want {
				t.Fatalf("GET %s = %d, want %d", path, w.Code, want)
			}
			for _, name := range []string{"Cache-Control", "Netlify-CDN-Cache-Control"} {
				if got := w.Header().Get(name); got != "private, no-store" {
					t.Errorf("GET %s %s = %q", path, name, got)
				}
			}
		}
	}
}

// 缺少时间戳的已签名会话在普通页面会被清理并跳转登录，公共 SEO 请求不应触发它。
func TestSEOBypassesLoadUser(t *testing.T) {
	r := newTestEngine()
	r.GET("/test-session", func(c *gin.Context) {
		s := sessions.Default(c)
		s.Set(middleware.SessionUserIDKey, uint(1))
		if err := s.Save(); err != nil {
			t.Fatal(err)
		}
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/test-session", nil))
	cookie := w.Result().Cookies()[0]
	for path, status := range map[string]int{"/robots.txt": 200, "/sitemap-posts/invalid.xml": 404, "/about": 302} {
		req := httptest.NewRequest("GET", path, nil)
		req.AddCookie(cookie)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status || (w.Header().Get("Set-Cookie") != "") != (path == "/about") {
			t.Errorf("%s status=%d set-cookie=%t", path, w.Code, w.Header().Get("Set-Cookie") != "")
		}
		if path == "/robots.txt" && w.Header().Get("Cache-Control") != "public, max-age=3600" {
			t.Error("robots.txt 未保留公共缓存")
		}
	}
}
