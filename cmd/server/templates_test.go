package main

import (
	"encoding/json"
	"html/template"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
	"zhulink/internal/models"

	"github.com/gin-gonic/gin"
)

// 模板和静态文件路径相对于仓库根目录
func TestMain(m *testing.M) {
	if err := os.Chdir("../.."); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

// 所有模板都能解析，并且带危险外链的帖子在各个列表页里渲染不出可执行的地址
func TestTemplatesRenderAndFilterDangerousURL(t *testing.T) {
	renderer := loadTemplates("./web/templates")

	posts := []models.Post{
		{ID: 1, Pid: "aaaaaaaa", Title: "危险链接", URL: "javascript:alert(document.domain)//"},
		{ID: 2, Pid: "bbbbbbbb", Title: "正常链接", URL: "https://example.com/a?b=1&c=2"},
	}
	render := func(name string, data gin.H) string {
		t.Helper()
		data["SiteURL"] = "https://zhulink.vip"
		data["CurrentPath"] = "/"
		w := httptest.NewRecorder()
		if err := renderer.Instance(name, data).Render(w); err != nil {
			t.Fatalf("渲染 %s 失败: %v", name, err)
		}
		return w.Body.String()
	}

	pages := map[string]string{
		"story/list.html":  render("story/list.html", gin.H{"Posts": posts, "Active": "top", "Title": "热门", "CurrentPage": 1, "TotalPages": 1}),
		"search.html":      render("search.html", gin.H{"Posts": posts, "Query": "x", "Total": int64(2), "CurrentPage": 1, "TotalPages": 1}),
		"user/public.html": render("user/public.html", gin.H{"User": models.User{ID: 1, Username: "u"}, "Posts": posts, "BookmarkedPosts": posts, "ActiveTab": "posts", "IsOwner": true}),
	}
	for name, html := range pages {
		if strings.Contains(html, "javascript:alert") {
			t.Errorf("%s 输出了 javascript: 链接", name)
		}
		if strings.Contains(html, "window.open('") {
			t.Errorf("%s 仍把链接直接拼进 window.open 的字符串参数", name)
		}
		if !strings.Contains(html, `class="src" href="https://example.com/a?b=1&amp;c=2"`) {
			t.Errorf("%s 没有输出正常的外链", name)
		}
		if !strings.Contains(html, `href="/p/aaaaaaaa"`) {
			t.Errorf("%s 危险链接的帖子应退化为普通站内链接", name)
		}
	}

	// 退出登录必须是 POST 表单，不能再有 GET 链接
	loggedIn := render("story/list.html", gin.H{"Posts": posts, "CurrentUser": &models.User{ID: 1, Username: "u"}, "UnreadCount": 0, "CurrentPage": 1, "TotalPages": 1})
	if strings.Contains(loggedIn, `href="/logout"`) || !strings.Contains(loggedIn, `<form action="/logout" method="POST">`) {
		t.Error("导航栏的退出登录不是 POST 表单")
	}

	confirm := render("admin/restore_confirm.html", gin.H{"Post": models.Post{Pid: "cccccccc", Title: "<b>被拦截</b>", User: models.User{ID: 2, Username: "author"}}})
	if !strings.Contains(confirm, `<form action="/admin/post/cccccccc/restore-ai-block" method="POST"`) || strings.Contains(confirm, "<b>被拦截</b>") {
		t.Error("恢复确认页没有 POST 表单，或标题未转义")
	}
}

// 帖子详情页：JSON-LD 是合法 JSON（正文/评论里的引号、换行、</script> 不会破坏结构），noindex 帖子不加载广告
func TestDetailJSONLDAndAds(t *testing.T) {
	renderer := loadTemplates("./web/templates")
	type flatComment struct {
		models.Comment
		ContentHTML template.HTML
		Floor       int
	}
	tricky := "第一行 \"引号\"\n</script><script>alert(1)</script> \\ 反斜杠"
	render := func(noIndex bool) string {
		t.Helper()
		post := models.Post{ID: 1, Pid: "aaaaaaaa", Title: tricky, Content: tricky, URL: "https://news.example.org/a",
			User: models.User{ID: 7, Username: "作者"}, Node: models.Node{Name: "技术"}, CreatedAt: time.Now(), UpdatedAt: time.Now()}
		comments := []flatComment{
			{Comment: models.Comment{ID: 11, Content: tricky, User: models.User{ID: 8, Username: "甲"}, CreatedAt: time.Now()}, Floor: 1},
			{Comment: models.Comment{ID: 12, Content: "二楼", User: models.User{ID: 9, Username: "乙"}, CreatedAt: time.Now()}, Floor: 2},
		}
		w := httptest.NewRecorder()
		data := gin.H{"Post": post, "Title": post.Title, "PostContent": template.HTML("<p>正文</p>"), "Comments": comments,
			"Description": tricky, "FullURL": "https://zhulink.vip/p/aaaaaaaa", "ImageURL": "https://zhulink.vip/static/img/logo.svg",
			"Author": "作者", "PublishedTime": "2026-01-01T00:00:00+08:00", "ModifiedTime": "2026-01-01T00:00:00+08:00",
			"UpvoteCount": int64(3), "BookmarkCount": int64(0), "DownvoteCount": int64(0), "NoIndex": noIndex,
			"SiteURL": "https://zhulink.vip", "CurrentPath": "/p/aaaaaaaa"}
		if err := renderer.Instance("story/detail.html", data).Render(w); err != nil {
			t.Fatalf("渲染详情页失败: %v", err)
		}
		return w.Body.String()
	}

	page := render(false)
	blocks := regexp.MustCompile(`(?s)<script type="application/ld\+json">(.*?)</script>`).FindAllStringSubmatch(page, -1)
	if len(blocks) != 2 {
		t.Fatalf("期望 2 段 JSON-LD（帖子 + 面包屑），得到 %d", len(blocks))
	}
	var posting struct {
		Type    string `json:"@type"`
		Text    string `json:"text"`
		Comment []struct {
			Text   string               `json:"text"`
			URL    string               `json:"url"`
			Author struct{ URL string } `json:"author"`
		} `json:"comment"`
		SharedContent struct{ URL string } `json:"sharedContent"`
	}
	if err := json.Unmarshal([]byte(blocks[0][1]), &posting); err != nil {
		t.Fatalf("帖子 JSON-LD 不是合法 JSON: %v\n%s", err, blocks[0][1])
	}
	if posting.Type != "DiscussionForumPosting" || posting.Text != tricky || len(posting.Comment) != 2 ||
		posting.Comment[0].Text != tricky || posting.Comment[0].URL != "https://zhulink.vip/p/aaaaaaaa#comment-11" ||
		posting.Comment[1].Author.URL != "https://zhulink.vip/u/9" || posting.SharedContent.URL != "https://news.example.org/a" {
		t.Errorf("帖子 JSON-LD 内容不对: %+v", posting)
	}
	var crumbs map[string]any
	if err := json.Unmarshal([]byte(blocks[1][1]), &crumbs); err != nil {
		t.Fatalf("面包屑 JSON-LD 不是合法 JSON: %v", err)
	}

	if !strings.Contains(page, "data-ad-client=") || !strings.Contains(page, `class="ad-ins"`) {
		t.Error("正常帖子应声明广告并输出广告位")
	}
	if p := render(true); strings.Contains(p, "data-ad-client") || strings.Contains(p, "ad-ins") || !strings.Contains(p, `content="noindex,follow"`) {
		t.Error("noindex 帖子要声明 noindex，且不加载广告")
	}
}

// 首页标题和 og:title 一致且不含换行，首页 JSON-LD 合法
func TestHomeTitleAndJSONLD(t *testing.T) {
	renderer := loadTemplates("./web/templates")
	w := httptest.NewRecorder()
	data := gin.H{"Active": "top", "Title": "热门话题", "CurrentPage": 1, "TotalPages": 1, "SiteURL": "https://zhulink.vip", "CurrentPath": "/",
		"Description": "d", "FullURL": "https://zhulink.vip/"}
	if err := renderer.Instance("story/list.html", data).Render(w); err != nil {
		t.Fatal(err)
	}
	page := w.Body.String()
	const want = "ZhuLink 竹林 | 去算法的高质量资讯社区"
	if !strings.Contains(page, "<title>"+want+"</title>") || !strings.Contains(page, `og:title" content="`+want+`"`) {
		t.Errorf("首页 <title> 与 og:title 不一致或含换行")
	}
	m := regexp.MustCompile(`(?s)<script type="application/ld\+json">(.*?)</script>`).FindStringSubmatch(page)
	var v map[string]any
	if m == nil || json.Unmarshal([]byte(m[1]), &v) != nil {
		t.Errorf("首页 JSON-LD 缺失或不合法")
	}
}
