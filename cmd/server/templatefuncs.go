package main

import (
	"html/template"
	"log"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
	"zhulink/internal/handlers"
	"zhulink/internal/utils"
)

// cssFiles 缓存 web/static/css 下的样式表：每页把需要的几份直接写进 <style>，
// 首屏只要一次请求就能画出来（静态文件随镜像发布，运行中不变；本地改了样式需重启）
var cssFiles sync.Map

func inlineCSS(names ...string) template.CSS {
	var b strings.Builder
	for _, name := range names {
		if v, ok := cssFiles.Load(name); ok {
			b.WriteString(v.(string))
			continue
		}
		data, err := os.ReadFile("./web/static/css/" + name + ".css")
		if err != nil {
			log.Printf("读取样式 %s 失败: %v", name, err)
			continue
		}
		cssFiles.Store(name, string(data))
		b.Write(data)
	}
	return template.CSS(b.String())
}

// pageItems 分页条要显示的页码：首页、末页、当前页前后各一页，中间用 0 表示省略号
func pageItems(current, total int) []int {
	if total <= 1 {
		return nil
	}
	var out []int
	last := 0
	for p := 1; p <= total; p++ {
		if p == 1 || p == total || (p >= current-1 && p <= current+1) {
			if last != 0 && p-last > 1 {
				out = append(out, 0)
			}
			out = append(out, p)
			last = p
		}
	}
	return out
}

// pageLink 第 n 页的地址；第 1 页不带 page 参数，和 canonical 保持一致。query 是除 page 外的参数（已编码）
func pageLink(path, query string, n int) string {
	q := query
	if n > 1 {
		if q != "" {
			q += "&"
		}
		q += "page=" + strconv.Itoa(n)
	}
	if q == "" {
		return path
	}
	return path + "?" + q
}

// host 外链的域名，去掉 www.，列表里显示来源用
func host(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(u.Hostname(), "www.")
}

type levelInfo struct {
	Name, Next    string
	Floor, Ceil   int
	Need, Percent int
}

var levelSteps = []struct {
	Min  int
	Name string
}{{0, "萌芽"}, {11, "破土"}, {51, "新竹"}, {201, "翠竹"}, {1000, "成林"}}

// level 竹笋对应的等级和到下一级的进度，和 utils.GetUserLevel 的划分一致
func level(points int) levelInfo {
	name, _ := utils.GetUserLevel(points)
	info := levelInfo{Name: name, Percent: 100}
	for i, s := range levelSteps {
		if s.Name != name {
			continue
		}
		info.Floor = s.Min
		if i+1 < len(levelSteps) {
			next := levelSteps[i+1]
			info.Next, info.Ceil = next.Name, next.Min
			info.Need = next.Min - points
			if span := next.Min - s.Min; span > 0 {
				info.Percent = max(2, min(100, (points-s.Min)*100/span))
			}
		}
	}
	return info
}

// readMinutes 按每分钟 400 字估算阅读时间
func readMinutes(content string) int {
	return max(1, (utf8.RuneCountInString(content)+399)/400)
}

func extraTemplateFuncs() template.FuncMap {
	return template.FuncMap{
		"css":         inlineCSS,
		"hasPrefix":   strings.HasPrefix,
		"pageItems":   pageItems,
		"pageLink":    pageLink,
		"host":        host,
		"level":       level,
		"readMinutes": readMinutes,
		"allNodes":    handlers.AllNodes,
		"weekTop":     handlers.LastWeekTop,
		"adClient":    func() string { return handlers.AdClient },
		"pathEscape":  url.PathEscape,
	}
}
