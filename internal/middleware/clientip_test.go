package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestRealClientIP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	newEngine := func(cfg CDNConfig) *gin.Engine {
		r := gin.New()
		_ = r.SetTrustedProxies([]string{"127.0.0.1"})
		r.TrustedPlatform = ClientIPHeader
		r.Use(RealClientIP(cfg))
		r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, c.ClientIP()) })
		return r
	}
	get := func(r *gin.Engine, headers map[string]string) string {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = "127.0.0.1:1234" // 本机 nginx
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Body.String()
	}

	cdn := CDNConfig{ClientIPHeader: "CF-Connecting-IP", SecretHeader: "X-CDN-Secret", Secret: "s3cret"}
	r := newEngine(cdn)
	edge := map[string]string{"X-Forwarded-For": "203.0.113.9, 198.51.100.1"} // 访客, CDN 节点

	cases := []struct {
		name    string
		headers map[string]string
		want    string
	}{
		{"密钥正确：用 CDN 头里的访客 IP", map[string]string{"CF-Connecting-IP": "203.0.113.9", "X-CDN-Secret": "s3cret"}, "203.0.113.9"},
		{"多个地址取第一个", map[string]string{"CF-Connecting-IP": "2001:db8::1, 10.0.0.1", "X-CDN-Secret": "s3cret"}, "2001:db8::1"},
		{"密钥错误：不信任 CDN 头", map[string]string{"CF-Connecting-IP": "1.2.3.4", "X-CDN-Secret": "wrong", "X-Forwarded-For": "198.51.100.7"}, "198.51.100.7"},
		{"直接伪造内部头无效", map[string]string{ClientIPHeader: "1.2.3.4", "X-Forwarded-For": "198.51.100.7"}, "198.51.100.7"},
		{"CDN 头不是合法 IP 时忽略", map[string]string{"CF-Connecting-IP": "<script>", "X-CDN-Secret": "s3cret", "X-Forwarded-For": "198.51.100.7"}, "198.51.100.7"},
	}
	for _, tc := range cases {
		if got := get(r, tc.headers); got != tc.want {
			t.Errorf("%s: ClientIP = %q，期望 %q", tc.name, got, tc.want)
		}
	}

	// 没配置 CDN：行为和原来一样，取 X-Forwarded-For 里最右边的非内网地址
	if got := get(newEngine(CDNConfig{}), edge); got != "198.51.100.1" {
		t.Errorf("未配置 CDN 时 ClientIP = %q", got)
	}
	// 没配置密钥：无条件信任 CDN 头（源站已限制只接受 CDN 回源的部署）
	if got := get(newEngine(CDNConfig{ClientIPHeader: "X-Nf-Client-Connection-Ip"}), map[string]string{"X-Nf-Client-Connection-Ip": "203.0.113.5"}); got != "203.0.113.5" {
		t.Errorf("无密钥配置时 ClientIP = %q", got)
	}
}
