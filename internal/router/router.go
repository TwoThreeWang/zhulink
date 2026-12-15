package router

import (
	"net/http"
	"time"
	"zhulink/internal/handlers"
	"zhulink/internal/middleware"
	"zhulink/internal/services"

	"github.com/gin-gonic/gin"
)

func RegisterRoutes(r *gin.Engine) {
	// Handlers
	authHandler := handlers.NewAuthHandler()
	storyHandler := handlers.NewStoryHandler()
	voteHandler := handlers.NewVoteHandler()
	userHandler := handlers.NewUserHandler()
	nodeHandler := handlers.NewNodeHandler()
	bookmarkHandler := handlers.NewBookmarkHandler()
	notificationHandler := handlers.NewNotificationHandler()
	adminHandler := handlers.NewAdminHandler()
	seoHandler := handlers.NewSEOHandler()
	imageHandler := handlers.NewImageHandler()
	pageHandler := handlers.NewPageHandler()

	// 404 Handler
	r.NoRoute(func(c *gin.Context) {
		handlers.RenderError(c, http.StatusNotFound, "您访问的页面不存在")
	})

	// SEO路由 (SEO Routes)
	r.GET("/robots.txt", seoHandler.RobotsTxt)     // robots.txt
	r.GET("/sitemap.xml", seoHandler.SitemapIndex) // sitemap index
	r.GET("/sitemap-static.xml", seoHandler.SitemapStaticXML)
	r.GET("/sitemap-posts/:page", seoHandler.SitemapPostsXML)
	r.GET("/feed.xml", seoHandler.RSSFeed)           // RSS feed (旧路径,保持兼容)
	r.GET("/feed", seoHandler.RSSFeed)               // RSS feed (新路径)
	r.StaticFile("/ads.txt", "./web/static/ads.txt") // Google AdSense 验证
	// IndexNow 验证文件 {apiKey}.txt：只精确注册配置的这一个地址。
	// 不能用通配的 /:key.txt，它会吞掉 /favicon.ico 等所有单层路径，让它们返回纯文本而不是 404 页
	if key := services.GetIndexNowService().GetKey(); key != "" {
		r.GET("/"+key+".txt", seoHandler.IndexNowKeyFile)
	}

	// SEO 路由与登录态无关，避免读取用户、续期会话或写入 Cookie。
	r.Use(middleware.LoadUser())

	// 公共路由 (Public Routes)
	r.GET("/", storyHandler.ListTop)                                             // 首页 - 热门文章
	r.GET("/new", storyHandler.ListNew)                                          // 最新文章
	r.GET("/search", middleware.RateLimit(30, time.Minute), storyHandler.Search) // 搜索页面（新搜索词会调 Ollama，按 IP 限流）
	r.GET("/p/:pid", storyHandler.Detail)                                        // 文章详情页
	r.GET("/t/:name", storyHandler.ListByNode)                                   // 节点下的文章列表
	r.GET("/top", storyHandler.Weekly)                                           // 周榜：跳到上一个完整的周
	r.GET("/top/:week", storyHandler.Weekly)                                     // 周榜 /top/2026-w47
	r.GET("/archive", storyHandler.Archive)                                      // 归档：跳到最近的月份
	r.GET("/archive/:month", storyHandler.Archive)                               // 按月归档 /archive/2026-11
	r.GET("/about", pageHandler.About)                                           // 关于与社区规则
	r.GET("/privacy", pageHandler.Privacy)                                       // 隐私政策
	r.GET("/nodes", nodeHandler.ListNodes)                                       // 所有节点列表
	r.GET("/u/:id", userHandler.Profile)                                         // 用户主页
	r.GET("/img/:id", imageHandler.Proxy)                                        // Imgur 图片反代（公开，带防盗链）
	r.GET("/unsubscribe", userHandler.ShowUnsubscribe)                           // 汇总邮件退订确认页（凭签名，无需登录）
	r.POST("/unsubscribe", userHandler.Unsubscribe)                              // 确认退订 / RFC 8058 一键退订

	r.GET("/signup", authHandler.ShowRegister)                                          // 注册页面
	r.POST("/signup", middleware.RateLimit(5, 10*time.Minute), authHandler.Register)    // 提交注册
	r.GET("/activate", authHandler.ShowActivate)                                        // 激活页面
	r.POST("/activate", middleware.RateLimit(10, 10*time.Minute), authHandler.Activate) // 提交激活
	r.GET("/login", authHandler.ShowLogin)                                              // 登录页面
	r.POST("/login", middleware.RateLimit(10, 10*time.Minute), authHandler.Login)       // 提交登录
	r.POST("/logout", authHandler.Logout)                                               // 退出登录（POST：GET 会被帖子里的图片地址触发）

	r.GET("/forgot_password", authHandler.ShowForgotPassword)                                       // 忘记密码页面
	r.POST("/forgot_password", middleware.RateLimit(3, 10*time.Minute), authHandler.ForgotPassword) // 提交忘记密码
	r.GET("/reset_password", authHandler.ShowResetPassword)                                         // 重置密码页面
	r.POST("/reset_password", middleware.RateLimit(10, 10*time.Minute), authHandler.ResetPassword)  // 提交重置密码

	// Google OAuth 路由 (Google OAuth Routes)
	r.GET("/auth/google", authHandler.GoogleLogin)             // Google 登录
	r.GET("/auth/google/callback", authHandler.GoogleCallback) // Google 回调

	// 受保护路由 (Protected Routes)
	authorized := r.Group("/")
	authorized.Use(middleware.AuthRequired())
	{
		authorized.GET("/submit", storyHandler.ShowCreate)             // 发布文章页面
		authorized.POST("/submit", storyHandler.Create)                // 提交发布文章
		authorized.POST("/p/:pid/comment", storyHandler.CreateComment) // 发表评论
		authorized.POST("/vote/:type/:id", voteHandler.Vote)           // 点赞/投票
		authorized.POST("/vote/:type/:id/down", voteHandler.Downvote)  // 踩/反对
		authorized.POST("/report/:type/:id", voteHandler.Report)       // 举报
		authorized.POST("/bookmark/:id", bookmarkHandler.Toggle)       // 收藏/取消收藏
		authorized.GET("/p/:pid/edit", storyHandler.ShowEdit)          // 编辑文章页面
		authorized.POST("/p/:pid/edit", storyHandler.Update)           // 提交文章更新

		authorized.DELETE("/p/:pid", storyHandler.Delete)              // 删除文章
		authorized.DELETE("/comment/:cid", storyHandler.DeleteComment) // 删除评论

		authorized.POST("/notifications/:id/read", notificationHandler.Read)    // 标记单条通知为已读
		authorized.DELETE("/notifications/:id", notificationHandler.Delete)     // 删除单条通知
		authorized.POST("/notifications/read-all", notificationHandler.ReadAll) // 全部通知标记为已读

		authorized.POST("/api/upload", imageHandler.Upload)     // 图片上传（handler 内按用户限流）
		authorized.GET("/api/link-info", storyHandler.LinkInfo) // 发帖时检查链接是否重复、读取网页标题（handler 内按用户限流）
	}

	// 仪表盘路由 (Dashboard Routes)
	dashboard := r.Group("/dashboard")
	dashboard.Use(middleware.AuthRequired())
	{
		dashboard.GET("", userHandler.Dashboard)                            // 仪表盘概览
		dashboard.GET("/notifications", notificationHandler.List)           // 我的通知列表
		dashboard.GET("/points", userHandler.PointLogs)                     // 积分记录
		dashboard.GET("/bookmarks", userHandler.Bookmarks)                  // 我的收藏
		dashboard.GET("/settings", userHandler.ShowSettings)                // 用户设置页面
		dashboard.POST("/settings", userHandler.UpdateSettings)             // 提交用户设置更新
		dashboard.POST("/settings/confirm-email", userHandler.ConfirmEmail) // 输入验证码确认新邮箱
		dashboard.POST("/checkin", userHandler.CheckIn)                     // 每日签到

		// Google 账号绑定路由
		// 绑定和登录共用 /auth/google/callback 回调
		dashboard.GET("/settings/bind-google", authHandler.BindGoogle)      // 绑定 Google 账号
		dashboard.POST("/settings/unbind-google", authHandler.UnbindGoogle) // 解除 Google 绑定
	}

	// RSS 阅读器（苗圃）已下线：旧入口和已被收录的热门订阅页永久跳回首页
	rssGone := func(c *gin.Context) { c.Redirect(http.StatusMovedPermanently, "/") }
	r.GET("/rss", rssGone)
	r.GET("/rss/popular", rssGone)

	// 管理员路由 (Admin Routes)
	admin := r.Group("/admin")
	admin.Use(middleware.AuthRequired())
	{
		admin.POST("/post/:pid/top", adminHandler.ToggleTop)                            // 置顶
		admin.POST("/post/:pid/move", adminHandler.MoveNode)                            // 移动节点
		admin.GET("/post/:pid/restore-ai-block", adminHandler.ShowRestoreAIBlockedPost) // 恢复确认页（通知里的链接指向这里，只展示不改数据）
		admin.POST("/post/:pid/restore-ai-block", adminHandler.RestoreAIBlockedPost)    // 恢复 AI 误判软删除帖子
		admin.POST("/user/:id/punish", adminHandler.PunishUser)                         // 惩罚用户
		admin.DELETE("/post/:pid", adminHandler.AdminDeletePost)                        // 管理员删除文章
		admin.DELETE("/comment/:cid", adminHandler.AdminDeleteComment)                  // 管理员删除评论
		admin.GET("/reports", adminHandler.ListReports)                                 // 举报列表
		admin.DELETE("/reports/:id", adminHandler.HandleReport)                         // 处理举报
		admin.GET("/users", adminHandler.ListUsers)                                     // 用户管理
	}
}
