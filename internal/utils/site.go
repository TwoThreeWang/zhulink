package utils

import (
	"os"
	"strconv"
	"strings"
)

// SiteURL 站点根地址：取 SITE_URL，未设置时用正式域名；不带末尾斜杠
func SiteURL() string {
	if u := strings.TrimRight(strings.TrimSpace(os.Getenv("SITE_URL")), "/"); u != "" {
		return u
	}
	return "https://zhulink.vip"
}

// AllowEmailSignup 是否开启邮箱注册：读取 ALLOW_EMAIL_SIGNUP，未配置或无法解析时默认开启
func AllowEmailSignup() bool {
	v := strings.TrimSpace(os.Getenv("ALLOW_EMAIL_SIGNUP"))
	if v == "" {
		return true
	}
	enabled, err := strconv.ParseBool(v)
	if err != nil {
		return true
	}
	return enabled
}
