package handlers

import (
	"crypto/subtle"
	"log"
	"net/http"
	"strings"
	"time"
	"zhulink/internal/db"
	"zhulink/internal/middleware"
	"zhulink/internal/models"
	"zhulink/internal/utils"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"zhulink/internal/services"
)

type AuthHandler struct {
	mailService *services.MailService
}

const sessionAbsoluteLifetime = 180 * 24 * time.Hour

// startUserSession 签发登录会话。sessionVersion 取用户当前的 SessionVersion，
// 之后用户退出或改密码使版本号加 1，这个会话就失效
func startUserSession(c *gin.Context, userID uint, sessionVersion int) error {
	now := time.Now()
	session := sessions.Default(c)
	session.Clear()
	session.Set(middleware.SessionUserIDKey, userID)
	session.Set(middleware.SessionVersionKey, sessionVersion)
	session.Set(middleware.SessionIssuedKey, now.Unix())
	session.Set(middleware.SessionRenewedKey, now.Unix())
	session.Set(middleware.SessionExpiresKey, now.Add(sessionAbsoluteLifetime).Unix())
	session.Options(middleware.SessionCookieOptions(middleware.SessionIdleMaxAge))
	return session.Save()
}

func NewAuthHandler() *AuthHandler {
	return &AuthHandler{
		mailService: services.NewMailService(),
	}
}

// checkHuman 人机校验：陷阱字段（正常用户看不到、不会填）+ 工作量证明
func checkHuman(c *gin.Context, scope string, minBits int) error {
	if c.PostForm("zl_trap") != "" {
		return services.ErrPowInvalid
	}
	return services.GetPowService().Verify(c.PostForm("pow_challenge"), c.PostForm("pow_nonce"), scope, minBits)
}

// renderRegister 渲染注册页，开启邮箱注册时签发新的 PoW 挑战；出错时保留已填的邮箱
func (h *AuthHandler) renderRegister(c *gin.Context, status int, errMsg, email string) {
	allowEmail := utils.AllowEmailSignup()
	data := gin.H{
		"Error":            errMsg,
		"Email":            email,
		"AllowEmailSignup": allowEmail,
	}
	if allowEmail {
		data["Pow"] = services.GetPowService().Issue("register", registerPowBits())
	}
	Render(c, status, "auth/register.html", data)
}

func (h *AuthHandler) ShowRegister(c *gin.Context) {
	h.renderRegister(c, http.StatusOK, "", "")
}

// createUser 创建新用户的通用函数
// password 为空表示没有密码（Google 注册），库里存空串：bcrypt 校验空串永远失败，无法用密码登录
func (h *AuthHandler) createUser(username, email, password string) (*models.User, error) {
	hash := ""
	if password != "" {
		var err error
		if hash, err = utils.HashPassword(password); err != nil {
			return nil, err
		}
	}

	user := models.User{
		Username: username,
		Email:    email,
		Password: hash,
		Avatar:   utils.GetRandomEmoji(), // 随机 emoji 头像
		Points:   0,                      // 默认 0 竹笋
	}

	if err := db.DB.Create(&user).Error; err != nil {
		return nil, err
	}

	return &user, nil
}

const (
	activationCodeTTL = 24 * time.Hour
	resetCodeTTL      = 15 * time.Minute
	maxVerifyAttempts = 5
	// 未激活超过这个时长的账号可被同邮箱重新注册覆盖，防止邮箱被别人抢注占用
	unactivatedReclaimAfter = time.Hour
)

// 激活邮件的发送上限：只统计真正发出的邮件，填错表单不占次数
const (
	registerSurgePerHour = 50  // 全站每小时超过这个数就熔断：新挑战改用高难度 PoW
	registerHardPerHour  = 200 // 发信硬上限，保护发信域名的信誉，到了才真正暂停注册
)

var (
	registerMailCounter  = middleware.NewLimiter(registerHardPerHour, time.Hour) // 全站计数，key 固定为 "all"
	registerMailPerEmail = middleware.NewLimiter(3, 24*time.Hour)                // 同一邮箱每天最多 3 封
	registerMailPerIP    = middleware.NewLimiter(10, 24*time.Hour)               // 同一 IP 每天最多 10 封
)

// registerPowBits 注册页当前要求的 PoW 难度：发信量激增时自动提高，正常用户只是多算几秒
func registerPowBits() int {
	if registerMailCounter.Count("all") >= registerSurgePerHour {
		return services.PowBitsHigh
	}
	return services.PowBitsNormal
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// findUserByEmail 按邮箱查用户，不区分大小写（兼容历史上按原样存下的大写邮箱）
func findUserByEmail(email string, user *models.User) error {
	return db.DB.Where("LOWER(email) = ?", normalizeEmail(email)).First(user).Error
}

// issueVerifyCode 生成新验证码，同时重置过期时间和校验次数
func issueVerifyCode(user *models.User, ttl time.Duration) string {
	code := utils.GenerateRandomCode(6)
	expires := time.Now().Add(ttl)
	user.VerifyCode, user.VerifyCodeExpiresAt, user.VerifyAttempts = code, &expires, 0
	db.DB.Model(user).Updates(map[string]interface{}{"verify_code": code, "verify_code_expires_at": expires, "verify_attempts": 0})
	return code
}

// verifyCodeCleared 清掉验证码的字段更新。只更新用到的列，不整行 Save：
// 整行保存会把并发变动的积分等字段覆盖回旧值
func verifyCodeCleared() map[string]interface{} {
	return map[string]interface{}{"verify_code": "", "verify_code_expires_at": nil, "verify_attempts": 0}
}

// uniqueUsername 用户名被占用（不区分大小写）时加随机后缀，避免注册 admin@任意域名 就得到和别人一样的名字
func uniqueUsername(base string) string {
	name := base
	for i := 0; i < 5; i++ {
		var count int64
		db.DB.Model(&models.User{}).Where("LOWER(username) = LOWER(?)", name).Count(&count)
		if count == 0 {
			return name
		}
		suffix := "_" + strings.ToLower(utils.RandStringBytesMaskImpr(4))
		name = utils.TruncateRunes(base, utils.MaxUsernameRunes-len(suffix)) + suffix
	}
	return name
}

// checkVerifyCode 校验邮件验证码：空码、过期、校验超过 maxVerifyAttempts 次都不通过。
// 次数在数据库里原子自增，并发请求也没法多猜
func checkVerifyCode(user *models.User, code string) bool {
	if user.VerifyCode == "" || user.VerifyCodeExpiresAt == nil || time.Now().After(*user.VerifyCodeExpiresAt) {
		return false
	}
	var attempts int
	if err := db.DB.Raw("UPDATE users SET verify_attempts = verify_attempts + 1 WHERE id = ? RETURNING verify_attempts", user.ID).Scan(&attempts).Error; err != nil {
		return false
	}
	if attempts > maxVerifyAttempts {
		db.DB.Model(user).Updates(map[string]interface{}{"verify_code": "", "verify_code_expires_at": nil})
		return false
	}
	return subtle.ConstantTimeCompare([]byte(user.VerifyCode), []byte(code)) == 1
}

func (h *AuthHandler) Register(c *gin.Context) {
	if !utils.AllowEmailSignup() {
		h.renderRegister(c, http.StatusForbidden, "当前已关闭邮箱注册，请使用 Google 账号注册", "")
		return
	}

	email := normalizeEmail(c.PostForm("email"))
	password := c.PostForm("password")

	// 出错时换一个新挑战重新渲染注册页
	fail := func(status int, msg string) {
		h.renderRegister(c, status, msg, email)
	}

	if err := checkHuman(c, "register", registerPowBits()); err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}

	// Extract username from email
	parts := strings.Split(email, "@")
	if len(parts) != 2 || !services.ValidEmailAddress(email) {
		fail(http.StatusBadRequest, "邮箱格式不正确")
		return
	}
	// 域名收不了信就不发激活邮件，避免退信拉低发信信誉；放在计数之前，不占用发信次数
	if err := services.CheckNewEmailDomain(email); err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	if !services.EmailDomainAcceptsMail(email) {
		fail(http.StatusBadRequest, services.ErrEmailDomain.Error())
		return
	}
	username := utils.SanitizeUsername(parts[0])

	if len(password) < 6 {
		fail(http.StatusBadRequest, "密码至少6位")
		return
	}

	// 已激活、或刚注册不到 1 小时的邮箱不能重复注册；
	// 未激活超过 1 小时的可能是别人抢注，也可能是本人放弃了，允许重新注册覆盖
	var existing models.User
	found := findUserByEmail(email, &existing) == nil
	if found && (existing.IsActivated || time.Since(existing.CreatedAt) < unactivatedReclaimAfter) {
		fail(http.StatusConflict, "邮箱已注册")
		return
	}

	if !registerMailPerEmail.Allow(email) {
		fail(http.StatusTooManyRequests, "该邮箱今天收到的激活邮件已达上限，请明天再试")
		return
	}
	if !registerMailPerIP.Allow(c.ClientIP()) {
		fail(http.StatusTooManyRequests, "注册太频繁，请明天再试")
		return
	}
	if !registerMailCounter.Allow("all") {
		log.Printf("[Register] 激活邮件已达每小时硬上限，暂停注册 (email=%s)", email)
		fail(http.StatusServiceUnavailable, "当前注册人数过多，请稍后再试")
		return
	}
	if registerMailCounter.Count("all") == registerSurgePerHour {
		log.Printf("[Register] 激活邮件 1 小时内达到 %d 封，注册页 PoW 难度提高到 %d 位", registerSurgePerHour, services.PowBitsHigh)
	}

	var user *models.User
	if found {
		hash, err := utils.HashPassword(password)
		if err != nil {
			fail(http.StatusInternalServerError, "注册失败，请稍后重试")
			return
		}
		// 重新计时，避免刚覆盖完又被别人覆盖
		if err := db.DB.Model(&existing).Updates(map[string]interface{}{"email": email, "password": hash, "created_at": time.Now()}).Error; err != nil {
			fail(http.StatusInternalServerError, "注册失败，请稍后重试")
			return
		}
		user = &existing
	} else {
		var err error
		if user, err = h.createUser(uniqueUsername(username), email, password); err != nil {
			fail(http.StatusConflict, "邮箱已注册")
			return
		}
	}

	// Send Activation Email
	code := issueVerifyCode(user, activationCodeTTL)
	h.mailService.SendWelcomeEmail(email, code)

	renderLogin(c, http.StatusOK, gin.H{"Success": "注册成功！激活码已发送至您的邮箱，请登录后激活。"})
}

func (h *AuthHandler) ShowActivate(c *gin.Context) {
	Render(c, http.StatusOK, "auth/activate.html", nil)
}

func (h *AuthHandler) Activate(c *gin.Context) {
	code := c.PostForm("code")
	// email := c.PostForm("email") // Optional if we require login first, but simpler to ask email + code?
	// User said: "Login... if !IsActive...". So maybe we require login first?
	// OR prompt email + code. Let's assume user is logged in if they click link? No, user enters code manually.
	// Best UX: Show simple form "Email + Code".
	email := c.PostForm("email")

	var user models.User
	if err := findUserByEmail(email, &user); err != nil {
		Render(c, http.StatusBadRequest, "auth/activate.html", gin.H{"Error": "用户不存在"})
		return
	}

	if user.IsActivated {
		renderLogin(c, http.StatusOK, gin.H{"Success": "账号已激活，请登录"})
		return
	}

	if !checkVerifyCode(&user, code) {
		Render(c, http.StatusBadRequest, "auth/activate.html", gin.H{"Error": "激活码错误或已失效，可通过「忘记密码」重新获取验证码完成激活"})
		return
	}

	updates := verifyCodeCleared()
	updates["is_activated"] = true
	if err := db.DB.Model(&user).Updates(updates).Error; err != nil {
		Render(c, http.StatusInternalServerError, "auth/activate.html", gin.H{"Error": "激活失败，请稍后重试", "Email": email})
		return
	}

	// 激活成功后自动登录
	if err := startUserSession(c, user.ID, user.SessionVersion); err != nil {
		renderLogin(c, http.StatusInternalServerError, gin.H{"Error": "登录状态保存失败，请重试"})
		return
	}

	c.Redirect(http.StatusFound, "/")
}

// renderLogin 渲染登录页，每次都签发新的 PoW 挑战。所有渲染登录页的地方都要走这里
func renderLogin(c *gin.Context, status int, data gin.H) {
	if data == nil {
		data = gin.H{}
	}
	data["Pow"] = services.GetPowService().Issue("login", services.PowBitsNormal)
	Render(c, status, "auth/login.html", data)
}

func (h *AuthHandler) ShowLogin(c *gin.Context) {
	renderLogin(c, http.StatusOK, nil)
}

func (h *AuthHandler) Login(c *gin.Context) {
	email := c.PostForm("email")
	password := c.PostForm("password")

	// 先做人机校验再查库、比对密码：撞库时每试一次都要付出算力
	if err := checkHuman(c, "login", services.PowBitsNormal); err != nil {
		renderLogin(c, http.StatusBadRequest, gin.H{"Error": err.Error(), "Email": email})
		return
	}

	var user models.User
	if err := findUserByEmail(email, &user); err != nil {
		renderLogin(c, http.StatusUnauthorized, gin.H{"Error": "邮箱或密码错误", "Email": email})
		return
	}

	if !utils.CheckPasswordHash(password, user.Password) {
		renderLogin(c, http.StatusUnauthorized, gin.H{"Error": "邮箱或密码错误", "Email": email})
		return
	}

	// 检查用户是否被封禁（到期的惩罚先解除）
	middleware.ClearExpiredPunishment(&user)
	if user.Status == 2 {
		renderLogin(c, http.StatusForbidden, gin.H{"Error": "您的账号已被封禁,无法登录。"})
		return
	}

	// 检查未激活
	if !user.IsActivated {
		Render(c, http.StatusUnauthorized, "auth/activate.html", gin.H{"Error": "账号未激活，请输入激活码", "Email": email})
		return
	}

	if err := startUserSession(c, user.ID, user.SessionVersion); err != nil {
		renderLogin(c, http.StatusInternalServerError, gin.H{"Error": "登录状态保存失败，请重试"})
		return
	}

	c.Redirect(http.StatusFound, "/")
}

// Logout 退出登录（POST）。不能用 GET：帖子里放一张地址是 /logout 的图片就能把所有浏览者登出
func (h *AuthHandler) Logout(c *gin.Context) {
	session := sessions.Default(c)
	// 会话存在 Cookie 里，光清 Cookie 作废不了已经泄露的副本；版本号加 1 让所有设备上的旧会话一起失效
	if u, exists := c.Get(middleware.CheckUserKey); exists {
		if _, err := middleware.RevokeSessions(u.(*models.User).ID); err != nil {
			log.Printf("revoke sessions for user %d failed: %v", u.(*models.User).ID, err)
		}
	}
	if err := middleware.ClearSession(session); err != nil {
		renderLogin(c, http.StatusInternalServerError, gin.H{"Error": "退出登录失败，请重试"})
		return
	}
	c.Redirect(http.StatusFound, "/")
}

// renderForgotPassword 渲染找回密码页，每次都签发新的 PoW 挑战
func (h *AuthHandler) renderForgotPassword(c *gin.Context, status int, errMsg, email string) {
	Render(c, status, "auth/forgot_password.html", gin.H{
		"Error": errMsg,
		"Email": email,
		"Pow":   services.GetPowService().Issue("reset", services.PowBitsNormal),
	})
}

func (h *AuthHandler) ShowForgotPassword(c *gin.Context) {
	h.renderForgotPassword(c, http.StatusOK, "", "")
}

// 同一邮箱每分钟 1 封、每天 5 封；同一 IP 每天最多 10 封重置邮件
var (
	resetMailMinuteLimiter = middleware.NewLimiter(1, time.Minute)
	resetMailDayLimiter    = middleware.NewLimiter(5, 24*time.Hour)
	resetMailPerIP         = middleware.NewLimiter(10, 24*time.Hour)
)

func (h *AuthHandler) ForgotPassword(c *gin.Context) {
	email := c.PostForm("email")

	if err := checkHuman(c, "reset", services.PowBitsNormal); err != nil {
		h.renderForgotPassword(c, http.StatusBadRequest, err.Error(), email)
		return
	}

	// 按邮箱和 IP 限流，防止轰炸同一个邮箱或换邮箱批量触发；在查库之前判断，不暴露邮箱是否存在
	emailKey := normalizeEmail(email)
	if !resetMailMinuteLimiter.Allow(emailKey) || !resetMailDayLimiter.Allow(emailKey) {
		h.renderForgotPassword(c, http.StatusTooManyRequests, "该邮箱请求过于频繁，请稍后再试", email)
		return
	}
	if !resetMailPerIP.Allow(c.ClientIP()) {
		h.renderForgotPassword(c, http.StatusTooManyRequests, "请求过于频繁，请明天再试", email)
		return
	}

	var user models.User
	if err := findUserByEmail(email, &user); err != nil {
		// Don't reveal user existence? Or just say sent.
		// For simplicity/UX: "If account exists, email sent."
		// But User wants "Password retrieval... verify code".
		// I'll update ResetCode and send.
		Render(c, http.StatusOK, "auth/reset_password.html", gin.H{"Success": "如果邮箱存在，验证码已发送。请查收并重置。", "Email": email})
		return
	}

	code := issueVerifyCode(&user, resetCodeTTL)
	h.mailService.SendPasswordResetEmail(user.Email, code)

	Render(c, http.StatusOK, "auth/reset_password.html", gin.H{"Email": email})
}

func (h *AuthHandler) ShowResetPassword(c *gin.Context) {
	email := c.Query("email")
	Render(c, http.StatusOK, "auth/reset_password.html", gin.H{"Email": email})
}

func (h *AuthHandler) ResetPassword(c *gin.Context) {
	email := c.PostForm("email")
	code := c.PostForm("code")
	newPassword := c.PostForm("password")

	var user models.User
	if err := findUserByEmail(email, &user); err != nil {
		Render(c, http.StatusBadRequest, "auth/reset_password.html", gin.H{"Error": "用户不存在", "Email": email})
		return
	}

	// 先查密码长度，输错密码不消耗验证码的校验次数
	if len(newPassword) < 6 {
		Render(c, http.StatusBadRequest, "auth/reset_password.html", gin.H{"Error": "密码至少6位", "Email": email})
		return
	}

	if !checkVerifyCode(&user, code) {
		Render(c, http.StatusBadRequest, "auth/reset_password.html", gin.H{"Error": "验证码错误或已失效，输错 5 次或超过 15 分钟需重新获取", "Email": email})
		return
	}

	hash, err := utils.HashPassword(newPassword)
	if err != nil {
		Render(c, http.StatusInternalServerError, "auth/reset_password.html", gin.H{"Error": "重置失败，请稍后重试", "Email": email})
		return
	}
	updates := verifyCodeCleared()
	updates["password"] = hash
	updates["is_activated"] = true // 能收到验证码就证明了邮箱归属，未激活账号顺便激活
	// 重置密码往往是因为账号被盗，旧会话全部作废
	updates["session_version"] = gorm.Expr("session_version + 1")
	if err := db.DB.Model(&user).Updates(updates).Error; err != nil {
		Render(c, http.StatusInternalServerError, "auth/reset_password.html", gin.H{"Error": "重置失败，请稍后重试", "Email": email})
		return
	}

	renderLogin(c, http.StatusOK, gin.H{"Success": "密码重置成功，请登录"})
}
