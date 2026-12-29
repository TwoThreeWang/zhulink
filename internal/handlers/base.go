package handlers

import (
	"net/http"
	"strings"
	"zhulink/internal/middleware"

	"github.com/gin-gonic/gin"
	"zhulink/internal/models"
	"zhulink/internal/utils"
)

// Render helper to inject common variables like 'current user'
func Render(c *gin.Context, code int, name string, obj gin.H) {
	if obj == nil {
		obj = gin.H{}
	}

	// Inject Current User
	if user, exists := c.Get(middleware.CheckUserKey); exists {
		obj["CurrentUser"] = user
		if count, ok := c.Get(middleware.UnreadCountKey); ok {
			obj["UnreadCount"] = int(count.(int64))
		} else {
			obj["UnreadCount"] = 0
		}
	}

	// Inject basic helpers if needed (or do it via template funcs)
	obj["CurrentPath"] = c.Request.URL.Path
	obj["StatusCode"] = code
	if _, ok := obj["Title"]; !ok {
		obj["Title"] = defaultTitle(name, code)
	}
	if _, ok := obj["NoIndex"]; !ok {
		obj["NoIndex"] = code >= 400 || shouldNoIndexRequest(c)
	}

	// Inject Site URL from environment variable
	obj["SiteURL"] = utils.SiteURL()
	if _, ok := obj["AllowEmailSignup"]; !ok {
		obj["AllowEmailSignup"] = utils.AllowEmailSignup()
	}

	// 详情页必须回源计数，其他页面的侧栏也可能包含刚下架的帖子。
	preventSharedCaching(c)

	c.HTML(code, name, obj)
}

func preventSharedCaching(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Netlify-CDN-Cache-Control", "private, no-store")
}

// defaultTitle 没有单独指定标题的页面（登录注册、错误页等）用的标题，显示在浏览器标签上
func defaultTitle(name string, code int) string {
	switch name {
	case "auth/login.html":
		return "登录"
	case "auth/register.html":
		return "注册"
	case "auth/activate.html":
		return "激活账号"
	case "auth/forgot_password.html":
		return "找回密码"
	case "auth/reset_password.html":
		return "重置密码"
	case "user/unsubscribe.html":
		return "退订每日回复汇总"
	case "error.html":
		if code == http.StatusNotFound {
			return "页面不存在"
		}
		return "出错了"
	}
	return ""
}

func shouldNoIndexRequest(c *gin.Context) bool {
	path := c.Request.URL.Path
	switch {
	case path == "/search":
		return true
	case path == "/login", path == "/signup", path == "/activate", path == "/forgot_password", path == "/reset_password":
		return true
	case strings.HasPrefix(path, "/dashboard/"), path == "/dashboard", strings.HasPrefix(path, "/admin/"):
		return true
	}

	page := c.Query("page")
	return page != "" && page != "1"
}

// HTMX Redirect helper
func HtmxRedirect(c *gin.Context, path string) {
	c.Header("HX-Redirect", path)
	c.Status(http.StatusOK) // HTMX handles the redirect on client side via header
}

// Error helper
func RenderError(c *gin.Context, code int, message string) {
	// Simple error page rendering
	Render(c, code, "error.html", gin.H{"Error": message})
}

func msg(err error) string {
	if err == nil {
		return ""
	}
	// Simple way to return cleaner errors, can be expanded
	return strings.Title(err.Error())
}

// restrictedMsg 用户被禁言或封禁时做不了 action 的提示，正常用户返回空串。
// 到期的禁言已在 LoadUser 中解除；被封禁的用户在 LoadUser 里就会被登出，这里的封禁判断只是兜底
func restrictedMsg(u *models.User, action string) string {
	switch u.Status {
	case 2:
		return "您的账号已被封禁，无法" + action + "。"
	case 1:
		return "您处于禁言状态，暂时无法" + action + "。"
	}
	return ""
}
