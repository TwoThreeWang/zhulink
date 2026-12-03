package utils

import (
	"html"
	"html/template"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// SanitizeHTML 使用 bluemonday 消毒 HTML，移除 script/style 等危险标签
func SanitizeHTML(htmlStr string) string {
	if htmlStr == "" {
		return ""
	}
	return policy.Sanitize(htmlStr)
}

// videoIDPattern 视频 ID 只允许这些字符，防止拼进 iframe src 时注入属性
var videoIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// EnhanceHTMLContent 为 HTML 中的图片增加安全和优化属性,并转换视频链接为嵌入式播放器
func EnhanceHTMLContent(htmlStr string) template.HTML {
	return enhanceHTML(htmlStr, false)
}

// enhanceHTML 同 EnhanceHTMLContent；eagerFirstImage 为 true 时第一张图不懒加载
func enhanceHTML(htmlStr string, eagerFirstImage bool) template.HTML {
	if htmlStr == "" {
		return ""
	}

	doc, err := goquery.NewDocumentFromReader(strings.NewReader(htmlStr))
	if err != nil {
		return template.HTML(htmlStr)
	}

	// 增强图片属性
	kept := 0
	doc.Find("img").Each(func(i int, s *goquery.Selection) {
		// 浏览器加载图片会带着登录 Cookie 发 GET，指向站内页面的"图片"等于替每个浏览者发请求
		if src, _ := s.Attr("src"); !allowedImageSrc(src) {
			s.Remove()
			return
		}
		s.SetAttr("referrerpolicy", "no-referrer")
		s.SetAttr("rel", "noopener")
		// 正文第一张图常在首屏、是 LCP 元素，懒加载会推迟它出现
		if !eagerFirstImage || kept > 0 {
			s.SetAttr("loading", "lazy")
		}
		kept++
		s.SetAttr("onerror", "this.onerror=null; this.src='/static/img/imgerr.svg'")
	})

	// 增强链接属性: 设置 noopener(安全) 和 nofollow(SEO)
	doc.Find("a").Each(func(i int, s *goquery.Selection) {
		href, _ := s.Attr("href")
		// 只处理外部链接，忽略内部锚点或相对路径
		if strings.HasPrefix(href, "http") {
			s.SetAttr("rel", "noopener nofollow")
		}
	})

	// 转换视频链接为嵌入式播放器
	doc.Find("p").Each(func(i int, s *goquery.Selection) {
		text := strings.TrimSpace(s.Text())

		// 检查是否为单独的视频链接
		if strings.HasPrefix(text, "http") && !strings.Contains(text, " ") {
			var embedHTML string

			// Bilibili 视频
			if strings.Contains(text, "bilibili.com/video/") {
				// 提取 BV 号
				parts := strings.Split(text, "/video/")
				if len(parts) > 1 {
					bvid := strings.Split(parts[1], "?")[0]
					bvid = strings.TrimSuffix(bvid, "/")
					if videoIDPattern.MatchString(bvid) {
						embedHTML = `<div class="video-container"><iframe src="https://player.bilibili.com/player.html?bvid=` + bvid + `&high_quality=1&autoplay=0" frameborder="0" allowfullscreen allow="accelerometer; autoplay; clipboard-write; encrypted-media; gyroscope; picture-in-picture"></iframe></div>`
					}
				}
			} else if strings.Contains(text, "b23.tv/") {
				// Bilibili 短链接,保留原链接提示用户
				embedHTML = `<p class="text-stone-500 text-sm">⚠️ 请使用完整的 Bilibili 视频链接 (bilibili.com/video/BV...)</p><p><a href="` + html.EscapeString(text) + `" target="_blank" rel="noopener noreferrer">` + html.EscapeString(text) + `</a></p>`
			} else if strings.Contains(text, "youtube.com/watch?v=") {
				// YouTube 视频
				parts := strings.Split(text, "v=")
				if len(parts) > 1 {
					videoID := strings.Split(parts[1], "&")[0]
					if videoIDPattern.MatchString(videoID) {
						embedHTML = `<div class="video-container"><iframe src="https://www.youtube.com/embed/` + videoID + `" frameborder="0" allowfullscreen allow="accelerometer; autoplay; clipboard-write; encrypted-media; gyroscope; picture-in-picture"></iframe></div>`
					}
				}
			} else if strings.Contains(text, "youtu.be/") {
				// YouTube 短链接
				parts := strings.Split(text, "youtu.be/")
				if len(parts) > 1 {
					videoID := strings.Split(parts[1], "?")[0]
					if videoIDPattern.MatchString(videoID) {
						embedHTML = `<div class="video-container"><iframe src="https://www.youtube.com/embed/` + videoID + `" frameborder="0" allowfullscreen allow="accelerometer; autoplay; clipboard-write; encrypted-media; gyroscope; picture-in-picture"></iframe></div>`
					}
				}
			}

			// 替换原链接为嵌入式播放器
			if embedHTML != "" {
				s.ReplaceWithHtml(embedHTML)
			}
		}
	})

	// goquery 会补全 <html><body>，这里只取 body 里的内容（净化后为空就返回空串）
	html, _ := doc.Find("body").Html()
	return template.HTML(html)
}

// FirstImageSrc 取渲染后正文里第一张图片的地址，用作分享封面。
// 取渲染结果而不是 Markdown 原文：代码块里的图片语法已被转义，不会被误当成封面
func FirstImageSrc(htmlStr template.HTML) string {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(htmlStr)))
	if err != nil {
		return ""
	}
	src := ""
	doc.Find("img").EachWithBreak(func(_ int, s *goquery.Selection) bool {
		v, _ := s.Attr("src")
		if v = strings.TrimSpace(v); v != "" && !isReservedHost(v) {
			src = v
			return false
		}
		return true
	})
	return src
}

// isReservedHost 教程里常写的示例域名（RFC 2606 / 6761 保留），不会是真实图片
func isReservedHost(src string) bool {
	u, err := url.Parse(src)
	if err != nil {
		return true
	}
	h := strings.ToLower(u.Hostname())
	if h == "" {
		return false // 站内相对地址
	}
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	for _, d := range []string{"example.com", "example.net", "example.org"} {
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	for _, tld := range []string{".example", ".test", ".invalid", ".localhost"} {
		if strings.HasSuffix(h, tld) {
			return true
		}
	}
	return false
}

// allowedImageSrc 图片地址只允许外站的 http/https 地址，以及本站的图片代理和静态文件
func allowedImageSrc(src string) bool {
	src = strings.TrimSpace(src)
	if isSiteImagePath(src) {
		return !strings.Contains(src, "..")
	}
	u, err := url.Parse(src)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	if site := siteHost(); site != "" && strings.EqualFold(u.Host, site) {
		return isSiteImagePath(u.Path) && !strings.Contains(u.Path, "..")
	}
	return true
}

func isSiteImagePath(p string) bool {
	return strings.HasPrefix(p, "/img/") || strings.HasPrefix(p, "/static/")
}

// siteHost 本站域名（取自 SITE_URL），用来识别写成绝对地址的站内链接
func siteHost() string {
	raw := os.Getenv("SITE_URL")
	if raw == "" {
		raw = "https://zhulink.vip"
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}

// FirstBlocks 取 HTML 片段的前 n 个顶层块（段落、标题、列表等），保证标签成对
func FirstBlocks(htmlStr string, n int) string {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(htmlStr))
	if err != nil {
		return ""
	}
	var b strings.Builder
	doc.Find("body").Children().EachWithBreak(func(i int, s *goquery.Selection) bool {
		if i >= n {
			return false
		}
		if out, err := goquery.OuterHtml(s); err == nil {
			b.WriteString(out)
			b.WriteByte('\n')
		}
		return true
	})
	return b.String()
}
