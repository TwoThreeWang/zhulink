package handlers

import (
	"errors"
	"fmt"
	"html"
	"log"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"zhulink/internal/db"
	"zhulink/internal/models"
	"zhulink/internal/services"
	"zhulink/internal/utils"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

type SEOHandler struct{}

const (
	sitemapPostPageSize = 45000
	seoCacheTTL         = 5 * time.Minute
	robotsCacheTTL      = time.Hour
)

// 大分片单独限制容量，不挤占详情页缓存。失效时直接释放所有旧条目。
var seoCache = utils.NewCache[string](8, seoCacheTTL)
var seoBuilds singleflight.Group
var errMissingShard = errors.New("sitemap shard not found")

func InvalidateSEOCache() {
	seoCache.Purge()
}

func cachedXMLResponse(c *gin.Context, siteURL, cacheSuffix, contentType string, build func() (string, error)) {
	// RSS 与 sitemap 仅在进程内复用，删帖后 CDN 和浏览器必须重新请求。
	preventSharedCaching(c)
	key := siteURL + ":" + cacheSuffix
	body, ok, version := seoCache.Get(key)
	if !ok {
		// 同一分片的并发请求只构建一次，失效后的请求不能复用旧查询。
		value, err, _ := seoBuilds.Do(fmt.Sprintf("%d:%s", version, key), func() (any, error) {
			if cached, hit, _ := seoCache.Get(key); hit {
				return cached, nil
			}
			xml, err := build()
			if err == nil {
				seoCache.SetIfCurrent(key, xml, version)
			}
			return xml, err
		})
		if errors.Is(err, errMissingShard) {
			c.String(http.StatusNotFound, "Not Found")
			return
		}
		if err != nil {
			log.Printf("[SEO] 构建 %s 失败: %v", cacheSuffix, err)
			c.String(http.StatusServiceUnavailable, "Service Unavailable")
			return
		}
		body = value.(string)
	}
	c.Header("Content-Type", contentType)
	c.String(http.StatusOK, body)
}

func NewSEOHandler() *SEOHandler {
	return &SEOHandler{}
}

// RobotsTxt 返回robots.txt内容(备用,优先使用静态文件)
func (h *SEOHandler) RobotsTxt(c *gin.Context) {
	siteURL := utils.SiteURL()
	content := fmt.Sprintf(`User-agent: *
Allow: /

# 禁止爬取用户后台和管理后台
Disallow: /dashboard/
Disallow: /admin/

# 禁止爬取登录注册页面
Disallow: /login
Disallow: /signup

# 禁止爬取API端点
Disallow: /vote/
Disallow: /bookmark/
Disallow: /report/

# Sitemap位置
Sitemap: %s/sitemap.xml

`, siteURL)

	c.Header("Content-Type", "text/plain; charset=utf-8")
	if len(c.Writer.Header().Values("Set-Cookie")) > 0 {
		preventSharedCaching(c)
	} else {
		control := fmt.Sprintf("public, max-age=%d", int(robotsCacheTTL/time.Second))
		c.Header("Cache-Control", control)
		c.Header("Netlify-CDN-Cache-Control", control)
	}
	c.String(http.StatusOK, content)
}

func buildSitemapIndexXML(siteURL, today string, postCount int64) string {
	postPages := int((postCount + sitemapPostPageSize - 1) / sitemapPostPageSize)

	var xml strings.Builder
	xml.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
`)
	xml.WriteString(fmt.Sprintf(`  <sitemap>
    <loc>%s/sitemap-static.xml</loc>
    <lastmod>%s</lastmod>
  </sitemap>
`, siteURL, today))

	for page := 1; page <= postPages; page++ {
		xml.WriteString(fmt.Sprintf(`  <sitemap>
    <loc>%s/sitemap-posts/%d.xml</loc>
    <lastmod>%s</lastmod>
  </sitemap>
`, siteURL, page, today))
	}

	xml.WriteString(`</sitemapindex>`)
	return xml.String()
}

// SitemapIndex 动态生成 sitemap index。
func (h *SEOHandler) SitemapIndex(c *gin.Context) {
	siteURL := utils.SiteURL()
	cachedXMLResponse(c, siteURL, "sitemap:index", "application/xml; charset=utf-8", func() (string, error) {
		var postCount int64
		if err := indexablePostsQuery().Count(&postCount).Error; err != nil {
			return "", err
		}
		return buildSitemapIndexXML(siteURL, time.Now().Format("2006-01-02"), postCount), nil
	})
}

func buildSitemapStaticXML(siteURL, today string, nodes []models.Node, nodeLastmodMap map[uint]string) string {
	var xml strings.Builder
	xml.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
`)

	xml.WriteString(fmt.Sprintf(`  <url>
    <loc>%s/</loc>
    <lastmod>%s</lastmod>
    <changefreq>daily</changefreq>
    <priority>1.0</priority>
  </url>
`, siteURL, today))

	xml.WriteString(fmt.Sprintf(`  <url>
    <loc>%s/new</loc>
    <lastmod>%s</lastmod>
    <changefreq>hourly</changefreq>
    <priority>0.9</priority>
  </url>
`, siteURL, today))

	xml.WriteString(fmt.Sprintf(`  <url>
    <loc>%s/nodes</loc>
    <lastmod>%s</lastmod>
    <changefreq>weekly</changefreq>
    <priority>0.8</priority>
  </url>
`, siteURL, today))

	for _, node := range nodes {
		nodeLastmod, ok := nodeLastmodMap[node.ID]
		if !ok {
			continue
		}

		xml.WriteString(fmt.Sprintf(`  <url>
    <loc>%s/t/%s</loc>
    <lastmod>%s</lastmod>
    <changefreq>daily</changefreq>
    <priority>0.7</priority>
  </url>
`, siteURL, escapeXML(url.PathEscape(node.Name)), nodeLastmod))
	}

	// 关于、隐私政策
	for _, p := range []string{"/about", "/privacy"} {
		xml.WriteString(fmt.Sprintf(`  <url>
    <loc>%s%s</loc>
    <changefreq>monthly</changefreq>
    <priority>0.4</priority>
  </url>
`, siteURL, p))
	}

	xml.WriteString(`</urlset>`)
	return xml.String()
}

// SitemapStaticXML 生成公共静态页和活跃节点页 sitemap（归档与周榜仅做导航发现，设 noindex 且不入 sitemap）。
func (h *SEOHandler) SitemapStaticXML(c *gin.Context) {
	siteURL := utils.SiteURL()
	cachedXMLResponse(c, siteURL, "sitemap:static", "application/xml; charset=utf-8", func() (string, error) {
		// 这里不能使用侧栏的失败回退，首次查询失败时会把空节点列表缓存下来。
		var nodes []models.Node
		if err := db.DB.Select("id", "name").Order("id ASC").Find(&nodes).Error; err != nil {
			return "", err
		}

		// 一次性查询每个节点的最新可收录文章更新时间，避免 N+1
		type nodeLatest struct {
			NodeID  uint
			Lastmod time.Time
		}
		var nodeLatestRows []nodeLatest
		if err := indexablePostsQuery().
			Select("node_id, MAX(updated_at) AS lastmod").
			Group("node_id").
			Find(&nodeLatestRows).Error; err != nil {
			return "", err
		}
		nodeLastmodMap := make(map[uint]string, len(nodeLatestRows))
		for _, r := range nodeLatestRows {
			nodeLastmodMap[r.NodeID] = r.Lastmod.Format("2006-01-02")
		}

		return buildSitemapStaticXML(siteURL, time.Now().Format("2006-01-02"), nodes, nodeLastmodMap), nil
	})
}

func buildSitemapPostsXML(siteURL string, posts []models.Post, now time.Time) string {
	var xml strings.Builder
	xml.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
`)

	for _, post := range posts {
		lastmod := post.UpdatedAt.Format("2006-01-02")
		daysSinceCreated := now.Sub(post.CreatedAt).Hours() / 24
		priority := 0.6
		changefreq := "weekly"

		if daysSinceCreated < 7 {
			priority = 0.8
			changefreq = "daily"
		} else if daysSinceCreated < 30 {
			priority = 0.7
			changefreq = "weekly"
		}

		xml.WriteString(fmt.Sprintf(`  <url>
    <loc>%s/p/%s</loc>
    <lastmod>%s</lastmod>
    <changefreq>%s</changefreq>
    <priority>%.1f</priority>
  </url>
`, siteURL, post.Pid, lastmod, changefreq, priority))
	}

	xml.WriteString(`</urlset>`)
	return xml.String()
}

// SitemapPostsXML 生成可索引帖子 sitemap 分片。
func (h *SEOHandler) SitemapPostsXML(c *gin.Context) {
	siteURL := utils.SiteURL()
	pageStr := strings.TrimSuffix(c.Param("page"), ".xml")
	page, err := strconv.Atoi(pageStr)
	if err != nil || page < 1 || page-1 > math.MaxInt/sitemapPostPageSize {
		preventSharedCaching(c)
		c.String(http.StatusNotFound, "Not Found")
		return
	}

	cachedXMLResponse(c, siteURL, fmt.Sprintf("sitemap:posts:%d", page), "application/xml; charset=utf-8", func() (string, error) {
		var posts []models.Post
		if err := indexablePostsQuery().
			Select("pid", "created_at", "updated_at").
			Order("created_at DESC, id DESC").
			Offset((page - 1) * sitemapPostPageSize).
			Limit(sitemapPostPageSize).
			Find(&posts).Error; err != nil {
			return "", err
		}
		if len(posts) == 0 && page > 1 {
			return "", errMissingShard
		}
		return buildSitemapPostsXML(siteURL, posts, time.Now()), nil
	})
}

// 拦截标记可能先于软删除写入，旧数据的 NULL 状态仍可展示。
func visiblePosts(d *gorm.DB) *gorm.DB {
	return d.Where("posts.index_status IS DISTINCT FROM ?", models.PostIndexStatusBlocked)
}

// indexablePostsScope 只保留可被搜索引擎收录的帖子（noindex 和 blocked 除外）
func indexablePostsScope(d *gorm.DB) *gorm.DB {
	return d.Where("index_status = ? OR index_status = '' OR index_status IS NULL", models.PostIndexStatusIndexable)
}

func indexablePostsQuery() *gorm.DB {
	return db.DB.Model(&models.Post{}).Scopes(indexablePostsScope)
}

func hasIndexablePost(filter models.Post) (bool, error) {
	var exists bool
	query := indexablePostsQuery().Select("1").Where(&filter)
	err := db.DB.Raw("SELECT EXISTS (?)", query).Scan(&exists).Error
	return exists, err
}

func buildRSSFeedXML(siteURL string, posts []models.Post, now time.Time) string {
	var rss strings.Builder
	rss.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:atom="http://www.w3.org/2005/Atom">
  <channel>
    <title>ZhuLink 竹林</title>
    <link>` + siteURL + `</link>
    <description>一个由用户分享、推荐优质资讯的社区，依靠用户共识挑出值得一读的内容</description>
    <language>zh-CN</language>
    <lastBuildDate>` + now.Format(time.RFC1123Z) + `</lastBuildDate>
    <atom:link href="` + siteURL + `/feed.xml" rel="self" type="application/rss+xml"/>
`)

	for _, post := range posts {
		link := fmt.Sprintf("%s/p/%s", siteURL, post.Pid)
		// 用净化过的渲染结果，不能直接输出用户原文：原文里的 "]]>" 能跳出 CDATA 注入任意 XML
		content := rssItemContent(post.Content, siteURL)
		content += fmt.Sprintf(`<p><br><a href="%s">评论也是内容的一部分，点击查看完整内容与讨论 →</a></p>`, link)

		rss.WriteString(`    <item>
      <title>` + escapeXML(post.Title) + `</title>
      <link>` + link + `</link>
      <description><![CDATA[` + cdataSafe(content) + `]]></description>
      <author>` + escapeXML(post.User.Username) + `</author>
      <category>` + escapeXML(post.Node.Name) + `</category>
      <pubDate>` + post.CreatedAt.Format(time.RFC1123Z) + `</pubDate>
      <guid isPermaLink="true">` + link + `</guid>
    </item>
`)
	}

	rss.WriteString(`  </channel>
</rss>`)
	return rss.String()
}

// RSS 保留可公开阅读的 noindex 帖子，排除被拦截和软删除的帖子。
func (h *SEOHandler) RSSFeed(c *gin.Context) {
	siteURL := utils.SiteURL()
	cachedXMLResponse(c, siteURL, "rss:feed", "application/rss+xml; charset=utf-8", func() (string, error) {
		var posts []models.Post
		if err := db.DB.Scopes(visiblePosts).Omit("vector_text", "embedding").Preload("User").Preload("Node").
			Order("created_at DESC, id DESC").Limit(20).Find(&posts).Error; err != nil {
			return "", err
		}
		return buildRSSFeedXML(siteURL, posts, time.Now()), nil
	})
}

// escapeXML 转义XML特殊字符，并去掉 XML 不允许出现的控制字符
func escapeXML(s string) string {
	// 使用html.EscapeString处理XML转义,它能正确处理中文
	return html.EscapeString(stripInvalidXMLChars(s))
}

// rssItemContent 把帖子正文渲染成净化后的 HTML，取前 3 个块，站内相对地址补成绝对地址
func rssItemContent(markdown, siteURL string) string {
	content := utils.FirstBlocks(string(utils.RenderMarkdown(markdown)), 3)
	return strings.NewReplacer(`src="/`, `src="`+siteURL+`/`, `href="/`, `href="`+siteURL+`/`).Replace(content)
}

// cdataSafe 让内容可以安全放进 CDATA：拆开 "]]>"，去掉非法字符
func cdataSafe(s string) string {
	return strings.ReplaceAll(stripInvalidXMLChars(s), "]]>", "]]]]><![CDATA[>")
}

// stripInvalidXMLChars 去掉 XML 1.0 不允许的字符（除 \t \n \r 外的控制字符等），否则整个 feed 解析失败
func stripInvalidXMLChars(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || r >= 0x10000 {
			return r
		}
		return -1
	}, s)
}

// IndexNowKeyFile 返回 IndexNow 验证文件内容（协议要求文件内容就是 key 本身）
// 只在配置了 key 时注册到 /{apiKey}.txt，见 router
func (h *SEOHandler) IndexNowKeyFile(c *gin.Context) {
	c.Header("Content-Type", "text/plain; charset=utf-8")
	c.String(http.StatusOK, services.GetIndexNowService().GetKey())
}
