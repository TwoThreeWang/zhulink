package utils

import (
	"os"
	"strings"
)

// SiteURL 站点根地址：取 SITE_URL，未设置时用正式域名；不带末尾斜杠
func SiteURL() string {
	if u := strings.TrimRight(strings.TrimSpace(os.Getenv("SITE_URL")), "/"); u != "" {
		return u
	}
	return "https://zhulink.vip"
}
