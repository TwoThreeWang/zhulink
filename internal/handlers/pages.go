package handlers

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"zhulink/internal/db"
	"zhulink/internal/middleware"
	"zhulink/internal/models"
	"zhulink/internal/services"
	"zhulink/internal/utils"

	"github.com/gin-gonic/gin"
	lru "github.com/hashicorp/golang-lru/v2"
	"gorm.io/gorm"
)

// AdClient AdSense 发布商 ID，模板里的广告位和广告脚本共用
const AdClient = "ca-pub-4678475430515042"

// AllNodes 供模板侧栏使用的节点列表（缓存 5 分钟）。没连数据库时（如模板测试）返回空
func AllNodes() []models.Node {
	if db.DB == nil {
		return nil
	}
	return allNodes()
}

// ================= 周榜 =================

// WeekPage 一周的热门帖子
type WeekPage struct {
	Slug, Label string
	Start, End  time.Time
	Posts       []models.Post
}

// isoWeekStart 某年第 week 周（ISO 8601，周一开始）的周一零点
func isoWeekStart(year, week int, loc *time.Location) time.Time {
	jan4 := time.Date(year, 1, 4, 0, 0, 0, 0, loc)
	offset := (int(jan4.Weekday()) + 6) % 7 // 距离那一周周一的天数
	return jan4.AddDate(0, 0, -offset+(week-1)*7)
}

func weekSlug(t time.Time) string {
	y, w := t.ISOWeek()
	return fmt.Sprintf("%d-w%02d", y, w)
}

// lastCompleteWeek 上一个已经结束的周：周榜只给结束了的周生成，内容不再变化
func lastCompleteWeek(now time.Time) time.Time {
	y, w := now.ISOWeek()
	return isoWeekStart(y, w, now.Location()).AddDate(0, 0, -7)
}

// interactionOrder 周榜排序：只看这一周内帖子得到的互动，不做时间衰减
const interactionJoins = `LEFT JOIN (SELECT post_id, COUNT(*) FILTER (WHERE value = 1) AS up FROM votes WHERE post_id IS NOT NULL GROUP BY post_id) wv ON wv.post_id = posts.id
LEFT JOIN (SELECT post_id, COUNT(*) AS n FROM bookmarks GROUP BY post_id) wb ON wb.post_id = posts.id
LEFT JOIN (SELECT post_id, COUNT(*) AS n FROM comments GROUP BY post_id) wc ON wc.post_id = posts.id`

func weekPosts(start time.Time, limit int) []models.Post {
	var posts []models.Post
	db.DB.Scopes(models.OmitHeavy, visiblePosts).Preload("User").Preload("Node").
		Joins(interactionJoins).
		Where("posts.created_at >= ? AND posts.created_at < ?", start, start.AddDate(0, 0, 7)).
		Order("COALESCE(wv.up, 0) + 2 * COALESCE(wc.n, 0) + 3 * COALESCE(wb.n, 0) + 0.05 * posts.views DESC, posts.created_at DESC").
		Limit(limit).Find(&posts)
	fillPostCounts(posts)
	return posts
}

func newWeekPage(start time.Time, limit int) WeekPage {
	_, w := start.ISOWeek()
	end := start.AddDate(0, 0, 6)
	return WeekPage{Slug: weekSlug(start), Label: fmt.Sprintf("%d 年第 %d 周", start.Year(), w), Start: start, End: end, Posts: weekPosts(start, limit)}
}

var weekTopCache struct {
	sync.Mutex
	page    WeekPage
	expires time.Time
}

// LastWeekTop 上周热门前 5 篇，侧栏用，缓存 10 分钟
func LastWeekTop() WeekPage {
	if db.DB == nil {
		return WeekPage{}
	}
	weekTopCache.Lock()
	defer weekTopCache.Unlock()
	if time.Now().Before(weekTopCache.expires) {
		return weekTopCache.page
	}
	weekTopCache.page = newWeekPage(lastCompleteWeek(time.Now()), 5)
	weekTopCache.expires = time.Now().Add(10 * time.Minute)
	return weekTopCache.page
}

// Weekly 周榜 /top/:week，例如 /top/2026-w47；/top 跳到上一个完整的周
func (h *StoryHandler) Weekly(c *gin.Context) {
	now := time.Now()
	slug := c.Param("week")
	if slug == "" {
		c.Redirect(http.StatusFound, "/top/"+weekSlug(lastCompleteWeek(now)))
		return
	}
	var year, week int
	if _, err := fmt.Sscanf(slug, "%d-w%d", &year, &week); err != nil || week < 1 || week > 53 {
		RenderError(c, http.StatusNotFound, "这一周的榜单不存在")
		return
	}
	start := isoWeekStart(year, week, now.Location())
	if start.After(lastCompleteWeek(now)) {
		RenderError(c, http.StatusNotFound, "这一周还没结束，榜单在下周一生成")
		return
	}
	if canonical := weekSlug(start); canonical != slug {
		// 写法不规范（如 2026-w5）的跳到规范地址，避免同一页有多个网址
		c.Redirect(http.StatusMovedPermanently, "/top/"+canonical)
		return
	}
	page := newWeekPage(start, 30)
	prev := start.AddDate(0, 0, -7)
	next := start.AddDate(0, 0, 7)
	data := gin.H{
		"Title":       page.Label + "热门",
		"Active":      "week",
		"Week":        page,
		"PrevWeek":    weekSlug(prev),
		"PrevLabel":   fmt.Sprintf("第 %d 周", isoWeekNum(prev)),
		"Description": fmt.Sprintf("竹林%s（%s – %s）最受欢迎的讨论，按竹笋、收藏和讨论排序。", page.Label, page.Start.Format("1 月 2 日"), page.End.Format("1 月 2 日")),
		"FullURL":     utils.SiteURL() + "/top/" + page.Slug,
		"NoIndex":     true,
	}
	if !next.After(lastCompleteWeek(now)) {
		data["NextWeek"] = weekSlug(next)
		data["NextLabel"] = fmt.Sprintf("第 %d 周", isoWeekNum(next))
	}
	Render(c, http.StatusOK, "story/weekly.html", data)
}

func isoWeekNum(t time.Time) int { _, w := t.ISOWeek(); return w }

// ================= 按月归档 =================

type monthCount struct {
	Month string
	Count int
}

// MonthNum 月份数字（"2026-05" → 5）：归档页按年分组后只显示月份
func (m monthCount) MonthNum() int {
	if len(m.Month) < 7 {
		return 0
	}
	n, _ := strconv.Atoi(m.Month[5:])
	return n
}

type archiveYear struct {
	Year   string
	Months []monthCount
}

// groupByYear 把（已按时间倒序的）月份按年分组，归档页每年一行
func groupByYear(months []monthCount) []archiveYear {
	var out []archiveYear
	for _, m := range months {
		if len(m.Month) < 4 {
			continue
		}
		y := m.Month[:4]
		if len(out) == 0 || out[len(out)-1].Year != y {
			out = append(out, archiveYear{Year: y})
		}
		out[len(out)-1].Months = append(out[len(out)-1].Months, m)
	}
	return out
}

var monthCache struct {
	sync.Mutex
	months  []monthCount
	expires time.Time
}

// archiveMonths 有帖子的月份和每月篇数，缓存 30 分钟
func archiveMonths() []monthCount {
	monthCache.Lock()
	defer monthCache.Unlock()
	if time.Now().Before(monthCache.expires) {
		return monthCache.months
	}
	var rows []monthCount
	db.DB.Model(&models.Post{}).Scopes(visiblePosts).Select("to_char(created_at, 'YYYY-MM') AS month, COUNT(*) AS count").
		Group("month").Order("month DESC").Scan(&rows)
	monthCache.months, monthCache.expires = rows, time.Now().Add(30*time.Minute)
	return rows
}

// Archive 按月归档 /archive/:month，例如 /archive/2026-11；/archive 跳到最近有帖子的月份
func (h *StoryHandler) Archive(c *gin.Context) {
	months := archiveMonths()
	month := c.Param("month")
	if month == "" {
		if len(months) == 0 {
			RenderError(c, http.StatusNotFound, "还没有归档")
			return
		}
		c.Redirect(http.StatusFound, "/archive/"+months[0].Month)
		return
	}
	start, err := time.ParseInLocation("2006-01", month, time.Now().Location())
	if err != nil {
		RenderError(c, http.StatusNotFound, "这个月份的归档不存在")
		return
	}
	page := parsePage(c)
	posts, total, totalPages := loadPostPage(func(d *gorm.DB) *gorm.DB {
		return d.Where("created_at >= ? AND created_at < ?", start, start.AddDate(0, 1, 0))
	}, "created_at DESC", page)
	if total == 0 {
		RenderError(c, http.StatusNotFound, "这个月没有帖子")
		return
	}
	label := fmt.Sprintf("%d 年 %d 月", start.Year(), int(start.Month()))
	Render(c, http.StatusOK, "story/archive.html", gin.H{
		"Title":       label + "归档",
		"Active":      "archive",
		"Month":       month,
		"MonthLabel":  label,
		"Years":       groupByYear(months),
		"Posts":       posts,
		"Total":       total,
		"CurrentPage": page,
		"TotalPages":  totalPages,
		"PagePath":    "/archive/" + month,
		"Description": fmt.Sprintf("竹林 %s发布的帖子，共 %d 篇，按发布时间排列。", label, total),
		"FullURL":     pageURL("/archive/"+month, page),
		"NoIndex":     true,
	})
}

// ================= 关于、隐私政策 =================

type PageHandler struct{}

func NewPageHandler() *PageHandler { return &PageHandler{} }

func (h *PageHandler) About(c *gin.Context) {
	Render(c, http.StatusOK, "static/about.html", gin.H{
		"Title":       "关于竹林与社区规则",
		"Active":      "about",
		"Description": "竹林是什么、热门怎么排序、竹笋怎么获得和扣除、发帖规则与常见问题。",
		"FullURL":     utils.SiteURL() + "/about",
	})
}

func (h *PageHandler) Privacy(c *gin.Context) {
	Render(c, http.StatusOK, "static/privacy.html", gin.H{
		"Title":       "隐私政策",
		"Active":      "privacy",
		"Description": "竹林收集哪些信息、怎么使用、Cookie 与第三方服务（Google AdSense、Google Analytics），以及如何删除你的数据。",
		"FullURL":     utils.SiteURL() + "/privacy",
	})
}

// ================= 我的收藏 =================

func (h *UserHandler) Bookmarks(c *gin.Context) {
	user := c.MustGet(middleware.CheckUserKey).(*models.User)
	page := parsePage(c)
	var total int64
	db.DB.Model(&models.Bookmark{}).Where("user_id = ?", user.ID).Count(&total)
	var bookmarks []models.Bookmark
	db.DB.Preload("Post", models.OmitHeavy).Preload("Post.Node").Preload("Post.User").
		Where("user_id = ?", user.ID).Order("created_at DESC").
		Limit(listPerPage).Offset((page - 1) * listPerPage).Find(&bookmarks)
	posts := make([]models.Post, 0, len(bookmarks))
	for _, b := range bookmarks {
		if b.Post.ID != 0 { // 帖子已被删除时预加载为空
			posts = append(posts, b.Post)
		}
	}
	fillPostCounts(posts)
	Render(c, http.StatusOK, "dashboard/bookmarks.html", gin.H{
		"Title":       "我的收藏",
		"AccActive":   "bookmarks",
		"Posts":       posts,
		"Total":       total,
		"CurrentPage": page,
		"TotalPages":  totalPagesFor(total),
		"PagePath":    "/dashboard/bookmarks",
	})
}

// ================= 发帖时的链接信息：是否重复、网页标题 =================

var linkTitleCache, _ = lru.New[string, string](2000)

// 每个用户 10 分钟内最多查 60 次，防止被当成代理去抓别的网站
var linkInfoLimiter = middleware.NewLimiter(60, 10*time.Minute)

func (h *StoryHandler) LinkInfo(c *gin.Context) {
	user := c.MustGet(middleware.CheckUserKey).(*models.User)
	u, ok := utils.NormalizeHTTPURL(c.Query("url"))
	if !ok || u == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "链接必须是以 http:// 或 https:// 开头的完整地址"})
		return
	}
	parsed, _ := url.Parse(u)
	resp := gin.H{"host": strings.TrimPrefix(parsed.Hostname(), "www.")}

	var dup models.Post
	variants := []string{u, strings.TrimSuffix(u, "/"), strings.TrimSuffix(u, "/") + "/"}
	if err := db.DB.Select("pid", "title", "created_at").Where("url IN ?", variants).Order("created_at ASC").First(&dup).Error; err == nil {
		resp["duplicate"] = gin.H{"pid": dup.Pid, "title": dup.Title, "ago": agoText(dup.CreatedAt)}
	}

	if title, ok := linkTitleCache.Get(u); ok {
		resp["title"] = title
	} else if linkInfoLimiter.Allow(strconv.FormatUint(uint64(user.ID), 10)) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		if title, err := services.FetchPageTitle(ctx, u); err == nil {
			linkTitleCache.Add(u, title)
			resp["title"] = title
		}
	}
	c.JSON(http.StatusOK, resp)
}

// agoText 和模板里的 timeAgo 一致的相对时间
func agoText(t time.Time) string {
	s := int(time.Since(t).Seconds())
	switch {
	case s < 60:
		return "刚刚"
	case s < 3600:
		return fmt.Sprintf("%d 分钟前", s/60)
	case s < 86400:
		return fmt.Sprintf("%d 小时前", s/3600)
	case s < 2592000:
		return fmt.Sprintf("%d 天前", s/86400)
	case s < 31536000:
		return fmt.Sprintf("%d 个月前", s/2592000)
	}
	return fmt.Sprintf("%d 年前", s/31536000)
}
