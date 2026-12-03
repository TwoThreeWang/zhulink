package middleware

import (
	"crypto/subtle"
	"log"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
)

// ClientIPHeader 内部请求头：只由 RealClientIP 写入，把 gin 的 TrustedPlatform 指向它后，
// 所有 c.ClientIP()（限流、浏览量去重等）拿到的就是 CDN 传来的真实访客 IP
const ClientIPHeader = "X-Zhulink-Client-Ip"

// CDNConfig 站点放在 CDN 后面时如何识别真实访客 IP，和具体 CDN 无关：
//   - Cloudflare：ClientIPHeader=CF-Connecting-IP，密钥头用 Transform Rules 添加
//   - Netlify：ClientIPHeader=X-Nf-Client-Connection-Ip，密钥头在代理规则的 headers 里添加
//
// 不配置时 c.ClientIP() 只认本机/内网反代，经过 CDN 时拿到的会是 CDN 节点的 IP
type CDNConfig struct {
	ClientIPHeader string // CDN 填写真实访客 IP 的请求头
	SecretHeader   string // CDN 回源时附带的密钥头名
	Secret         string // 密钥值；请求带对了才信任 ClientIPHeader，防止绕过 CDN 直连源站伪造 IP
}

// CDNConfigFromEnv 读取 CDN_CLIENT_IP_HEADER、CDN_SECRET_HEADER（默认 X-CDN-Secret）、CDN_SECRET
func CDNConfigFromEnv() CDNConfig {
	cfg := CDNConfig{
		ClientIPHeader: strings.TrimSpace(os.Getenv("CDN_CLIENT_IP_HEADER")),
		SecretHeader:   strings.TrimSpace(os.Getenv("CDN_SECRET_HEADER")),
		Secret:         os.Getenv("CDN_SECRET"),
	}
	if cfg.SecretHeader == "" {
		cfg.SecretHeader = "X-CDN-Secret"
	}
	if cfg.ClientIPHeader != "" && cfg.Secret == "" {
		log.Printf("警告：配置了 CDN_CLIENT_IP_HEADER 但没有 CDN_SECRET，任何能直连源站的人都能伪造 IP 绕过限流；" +
			"只有源站已限制为只接受 CDN 回源时才可以这样配置")
	}
	return cfg
}

// RealClientIP 校验请求来自 CDN 后，把 CDN 头里的访客 IP 写进 ClientIPHeader。
// 外部传入的 ClientIPHeader 一律丢弃，不能靠它伪造
func RealClientIP(cfg CDNConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Request.Header
		h.Del(ClientIPHeader)
		if cfg.ClientIPHeader != "" && cfg.fromCDN(h) {
			if ip := firstIP(h.Get(cfg.ClientIPHeader)); ip != "" {
				h.Set(ClientIPHeader, ip)
			}
		}
		c.Next()
	}
}

func (cfg CDNConfig) fromCDN(h http.Header) bool {
	if cfg.Secret == "" {
		return true
	}
	return subtle.ConstantTimeCompare([]byte(h.Get(cfg.SecretHeader)), []byte(cfg.Secret)) == 1
}

// firstIP 取头里的第一个地址（有的 CDN 写成 "client, proxy"），不是合法 IP 返回空串
func firstIP(v string) string {
	v, _, _ = strings.Cut(v, ",")
	if ip := net.ParseIP(strings.TrimSpace(v)); ip != nil {
		return ip.String()
	}
	return ""
}
