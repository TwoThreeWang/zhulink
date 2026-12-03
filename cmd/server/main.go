package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"zhulink/internal/db"
	"zhulink/internal/handlers"
	"zhulink/internal/middleware"
	"zhulink/internal/router"
	"zhulink/internal/services"

	"github.com/gin-contrib/gzip"
	"github.com/gin-contrib/multitemplate"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
	"github.com/microcosm-cc/bluemonday"
)

func main() {
	mainCtx, stopMain := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopMain()

	// Load .env file
	if err := godotenv.Load(); err != nil {
		log.Println("No .env file found, finding env vars from system")
	}

	// 显式设置模式
	if mode := os.Getenv("GIN_MODE"); mode != "" {
		gin.SetMode(mode)
	} else if os.Getenv("PORT") != "" {
		gin.SetMode(gin.ReleaseMode)
	}

	// Initialize Database
	db.Init()

	// 初始化 Google OAuth
	handlers.InitGoogleOAuth()

	// 初始化异步排名服务
	rankingSvc := services.GetRankingService()

	// 启动每日评论汇总邮件任务
	services.StartCommentDigest(mainCtx)

	// 启动文章分数定时更新任务：启动时一次，之后每 10 分钟一次
	rankingSvc.StartScheduledScoreUpdate(mainCtx)

	// Initialize Gin
	r := gin.Default()
	// 只信任本机和内网的反向代理（如 nginx）转发的 X-Forwarded-For，
	// 否则客户端可以伪造 IP 绕过限流
	if err := r.SetTrustedProxies([]string{"127.0.0.1", "::1", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}); err != nil {
		log.Fatalf("set trusted proxies: %v", err)
	}
	// 经过 CDN 时，真实访客 IP 由 RealClientIP 校验后写进内部头，c.ClientIP() 优先读它
	r.TrustedPlatform = middleware.ClientIPHeader
	r.Use(middleware.RealClientIP(middleware.CDNConfigFromEnv()))

	// Setup Sessions
	authKey := loadSessionKey("SESSION_AUTH_KEY", 64)
	encryptionKey := loadSessionKey("SESSION_ENCRYPTION_KEY", 32)
	store := cookie.NewStore(authKey, encryptionKey)

	// 配置cookie选项以支持iOS等移动设备
	store.Options(middleware.SessionCookieOptions(middleware.SessionIdleMaxAge))

	// 基础安全响应头，放在最前面，静态文件和错误页也带上
	r.Use(middleware.SecurityHeaders())
	// 请求体上限：普通表单 2MB（10 万字的中文正文经 URL 编码约 1MB），图片上传 12MB
	r.Use(middleware.BodyLimit(2<<20, "/api/upload", 12<<20))

	r.Use(sessions.Sessions("zhulink_session", store))

	// Gzip 压缩中间件（对文本类型响应启用压缩）
	r.Use(gzip.Gzip(gzip.DefaultCompression))

	// Load Templates using Multitemplate to avoid collision and allow handler names
	r.HTMLRender = loadTemplates("./web/templates")

	// Static Assets with Cache Headers (1 year for versioned files)
	r.Use(staticCacheMiddleware())
	r.Static("/static", "./web/static")

	// Middleware
	r.Use(middleware.LoadUser())

	// Register Routes
	router.RegisterRoutes(r)

	port := os.Getenv("PORT")
	if port == "" {
		port = "32919"
	}

	// 配置 http.Server
	srv := &http.Server{
		Addr:    ":" + port,
		Handler: r,
		// 请求头 10 秒内必须发完（防慢速连接占用）；整个请求和响应各留 60 秒：
		// 上传图片要先收完最大 10MB 的文件，再等 Imgur 最长 30 秒，原来的 10s/20s 会把慢网上传掐断
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	// 在 goroutine 中启动服务器
	go func() {
		log.Printf("ZhuLink server starting on %s", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen: %s\n", err)
		}
	}()

	// 等待终止信号（由 mainCtx 监听）
	<-mainCtx.Done()
	log.Println("Shutting down server...")

	// 停止后台 worker
	rankingSvc.Shutdown()

	// 给予 5 秒的缓冲时间来处理现有请求
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Fatal("Server forced to shutdown:", err)
	}

	log.Println("Server exiting")
}

func loadSessionKey(name string, size int) []byte {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		if gin.Mode() == gin.ReleaseMode {
			log.Fatalf("%s must be set in production", name)
		}

		key := make([]byte, size)
		if _, err := rand.Read(key); err != nil {
			log.Fatalf("generate development %s failed: %v", name, err)
		}
		log.Printf("%s not set; using an ephemeral development key", name)
		return key
	}

	key, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(key) != size {
		log.Fatalf("%s must be standard Base64 encoding exactly %d bytes", name, size)
	}
	return key
}

// assetURLs 缓存 asset 模板函数算出的带哈希地址
var assetURLs sync.Map

func loadTemplates(templatesDir string) multitemplate.Renderer {
	r := multitemplate.NewRenderer()

	layouts, err := filepath.Glob(templatesDir + "/layouts/*.html")
	if err != nil {
		panic(err)
	}

	includes, err := filepath.Glob(templatesDir + "/includes/*.html")
	if err != nil {
		panic(err)
	}

	components, err := filepath.Glob(templatesDir + "/components/*.html")
	if err != nil {
		panic(err)
	}

	// Helper to assemble files
	assemble := func(view string) []string {
		files := make([]string, 0)
		files = append(files, layouts...)
		files = append(files, includes...)
		files = append(files, components...)
		files = append(files, view)
		return files
	}

	// FuncMap
	funcMap := template.FuncMap{
		"dict": func(values ...interface{}) (map[string]interface{}, error) {
			if len(values)%2 != 0 {
				return nil, fmt.Errorf("invalid dict call")
			}
			dict := make(map[string]interface{}, len(values)/2)
			for i := 0; i < len(values); i += 2 {
				key, ok := values[i].(string)
				if !ok {
					return nil, fmt.Errorf("dict keys must be strings")
				}
				dict[key] = values[i+1]
			}
			return dict, nil
		},
		// asset 返回带内容哈希的静态文件地址：静态文件缓存一年且 immutable，
		// 文件内容一变 URL 就变，浏览器和 CDN 才会取新版本
		// 哈希按文件只算一次（静态文件随镜像发布，运行中不变；本地改了静态文件需重启）
		"asset": func(path string) string {
			if u, ok := assetURLs.Load(path); ok {
				return u.(string)
			}
			data, err := os.ReadFile("./web/static/" + path)
			if err != nil {
				return "/static/" + path
			}
			sum := sha256.Sum256(data)
			u := fmt.Sprintf("/static/%s?v=%x", path, sum[:5])
			assetURLs.Store(path, u)
			return u
		},
		"add": func(a, b int) int {
			return a + b
		},
		"sub": func(a, b int) int {
			return a - b
		},
		"iterate": func(count int) []int {
			var items []int
			for i := 1; i <= count; i++ {
				items = append(items, i)
			}
			return items
		},
		"lt": func(a, b int) bool {
			return a < b
		},
		"timeAgo": func(t interface{}) string {
			var timeVal time.Time
			switch v := t.(type) {
			case time.Time:
				timeVal = v
			default:
				return ""
			}

			duration := time.Since(timeVal)
			seconds := int(duration.Seconds())

			if seconds < 60 {
				return fmt.Sprintf("%d秒前", seconds)
			} else if seconds < 3600 {
				return fmt.Sprintf("%d分钟前", seconds/60)
			} else if seconds < 86400 {
				return fmt.Sprintf("%d小时前", seconds/3600)
			} else if seconds < 2592000 {
				return fmt.Sprintf("%d天前", seconds/86400)
			} else if seconds < 31536000 {
				return fmt.Sprintf("%d个月前", seconds/2592000)
			}
			return fmt.Sprintf("%d年前", seconds/31536000)
		},
		"eq": func(a, b interface{}) bool {
			return a == b
		},
		"gt": func(a, b int) bool {
			return a > b
		},
		"safeHTML": func(s string) template.HTML {
			return template.HTML(s)
		},
		"safeNotificationHTML": func(s string) template.HTML {
			p := bluemonday.StrictPolicy()
			p.AllowElements("br")
			p.AllowAttrs("href", "target", "class").OnElements("a")
			return template.HTML(p.Sanitize(s))
		},
		"stripHTML": func(s string) string {
			var result []rune
			inTag := false
			for _, r := range s {
				if r == '<' {
					inTag = true
				} else if r == '>' {
					inTag = false
				} else if !inTag {
					result = append(result, r)
				}
			}
			text := string(result)
			text = strings.ReplaceAll(text, "&nbsp;", " ")
			text = strings.ReplaceAll(text, "&amp;", "&")
			text = strings.ReplaceAll(text, "&lt;", "<")
			text = strings.ReplaceAll(text, "&gt;", ">")
			text = strings.ReplaceAll(text, "&quot;", "\"")
			text = strings.ReplaceAll(text, "&#39;", "'")
			return strings.TrimSpace(text)
		},
		"urlquery": func(s string) string {
			return url.QueryEscape(s)
		},
	}
	for k, v := range extraTemplateFuncs() {
		funcMap[k] = v
	}

	// Manual registration to ensure keys match handler expectation
	r.AddFromFilesFuncs("auth/login.html", funcMap, assemble(templatesDir+"/views/auth/login.html")...)
	r.AddFromFilesFuncs("auth/register.html", funcMap, assemble(templatesDir+"/views/auth/register.html")...)
	r.AddFromFilesFuncs("auth/activate.html", funcMap, assemble(templatesDir+"/views/auth/activate.html")...)
	r.AddFromFilesFuncs("auth/forgot_password.html", funcMap, assemble(templatesDir+"/views/auth/forgot_password.html")...)
	r.AddFromFilesFuncs("auth/reset_password.html", funcMap, assemble(templatesDir+"/views/auth/reset_password.html")...)
	r.AddFromFilesFuncs("story/list.html", funcMap, assemble(templatesDir+"/views/story/list.html")...)
	r.AddFromFilesFuncs("story/detail.html", funcMap, assemble(templatesDir+"/views/story/detail.html")...)
	r.AddFromFilesFuncs("story/create.html", funcMap, assemble(templatesDir+"/views/story/create.html")...)
	r.AddFromFilesFuncs("story/edit.html", funcMap, assemble(templatesDir+"/views/story/edit.html")...)
	r.AddFromFilesFuncs("user/public.html", funcMap, assemble(templatesDir+"/views/user/public.html")...)
	r.AddFromFilesFuncs("user/unsubscribe.html", funcMap, assemble(templatesDir+"/views/user/unsubscribe.html")...)
	r.AddFromFilesFuncs("dashboard/overview.html", funcMap, assemble(templatesDir+"/views/dashboard/overview.html")...)
	r.AddFromFilesFuncs("notification/list.html", funcMap, assemble(templatesDir+"/views/notification/list.html")...)
	r.AddFromFilesFuncs("dashboard/points.html", funcMap, assemble(templatesDir+"/views/dashboard/points.html")...)
	r.AddFromFilesFuncs("dashboard/settings.html", funcMap, assemble(templatesDir+"/views/dashboard/settings.html")...)
	r.AddFromFilesFuncs("node/list.html", funcMap, assemble(templatesDir+"/views/node/list.html")...)
	r.AddFromFilesFuncs("search.html", funcMap, assemble(templatesDir+"/views/search.html")...)
	r.AddFromFilesFuncs("error.html", funcMap, assemble(templatesDir+"/views/error.html")...)
	r.AddFromFilesFuncs("admin/reports.html", funcMap, assemble(templatesDir+"/views/admin/reports.html")...)
	r.AddFromFilesFuncs("admin/users.html", funcMap, assemble(templatesDir+"/views/admin/users.html")...)
	r.AddFromFilesFuncs("admin/restore_confirm.html", funcMap, assemble(templatesDir+"/views/admin/restore_confirm.html")...)
	r.AddFromFilesFuncs("story/weekly.html", funcMap, assemble(templatesDir+"/views/story/weekly.html")...)
	r.AddFromFilesFuncs("story/archive.html", funcMap, assemble(templatesDir+"/views/story/archive.html")...)
	r.AddFromFilesFuncs("dashboard/bookmarks.html", funcMap, assemble(templatesDir+"/views/dashboard/bookmarks.html")...)
	r.AddFromFilesFuncs("static/about.html", funcMap, assemble(templatesDir+"/views/static/about.html")...)
	r.AddFromFilesFuncs("static/privacy.html", funcMap, assemble(templatesDir+"/views/static/privacy.html")...)

	return r
}

// staticCacheMiddleware 为静态资源添加缓存头
func staticCacheMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/static/") {
			if c.Query("v") != "" {
				// asset 函数生成的带内容哈希地址：内容一变地址就变，可以缓存 1 年
				c.Header("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				// 直接引用的地址（如 logo.svg）：文件更新后地址不变，只缓存 1 天
				c.Header("Cache-Control", "public, max-age=86400")
			}
		}
		c.Next()
	}
}
