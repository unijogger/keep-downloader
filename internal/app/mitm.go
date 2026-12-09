package app

import (
	"errors"
	"fmt"
	"log"
	"net"
	"strings"

	"github.com/unijogger/keep-downloader/internal/lang"
)

// 解密规则决定 443 端口上哪些网站在本机解密, 每行一条:
//
//	*                全部网站
//	example.com      只有 example.com
//	*.example.com    example.com 和它的所有子域
//	!规则            不解密, 如 !*.bank.example
//	# 开头           注释
//
// 后面的行覆盖前面的: 一个网站按最后一条匹配它的规则处理, 没有规则匹配时不解密。
// 默认的 "*" 解密全部。其它端口不看规则, 一律原样转发 (见 proxy.go)。

type mitmRule struct {
	skip     bool   // 以 ! 开头: 不解密
	all      bool   // *
	wildcard bool   // *.domain
	domain   string // 小写, 不含 "*."
}

type mitmRules []mitmRule

// parseMITMRules 解析规则; 写错的行报出行号与内容。没有一条规则时也算写错:
// 什么都不解密时写 !*, 免得清空文本框后所有插件悄悄失效。
func parseMITMRules(text string) (mitmRules, error) {
	var rules mitmRules
	for i, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var r mitmRule
		if strings.HasPrefix(line, "!") {
			r.skip = true
			line = strings.TrimSpace(line[1:])
		}
		switch {
		case line == "*":
			r.all = true
		case strings.HasPrefix(line, "*."):
			r.wildcard = true
			r.domain = strings.ToLower(line[2:])
		default:
			r.domain = strings.ToLower(line)
		}
		if !r.all && !validRuleHost(r.domain) {
			return nil, fmt.Errorf(lang.T("解密规则第 %d 行「%s」写错了: 每行写一个网站, 如 example.com、*.example.com 或 *, 前面加 ! 表示不解密",
				"Line %d of the decryption rules (%q) isn't valid. Write one site per line, such as example.com, *.example.com or *; put ! in front to skip it."),
				i+1, strings.TrimSpace(raw))
		}
		rules = append(rules, r)
	}
	if len(rules) == 0 {
		return nil, errors.New(lang.T("解密规则里至少要有一条规则; 不想解密任何网站时写 !*",
			"The decryption rules need at least one rule. To decrypt no site, write !*"))
	}
	return rules, nil
}

// validRuleHost 判断规则里的网站名: 域名 (字母、数字、连字符, 以点分隔) 或 IP 地址。
// 带协议、端口、路径或空格的都不是。
func validRuleHost(h string) bool {
	if net.ParseIP(strings.Trim(h, "[]")) != nil {
		return true
	}
	if h == "" || len(h) > 253 || strings.HasPrefix(h, ".") || strings.HasSuffix(h, ".") || strings.Contains(h, "..") {
		return false
	}
	for _, c := range h {
		switch {
		case c == '.' || c == '-' || c == '_':
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c > 127: // 中文等国际化域名
		default:
			return false
		}
	}
	return true
}

// decrypt 判断 host (不含端口) 是否解密。
func (rs mitmRules) decrypt(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	on := false
	for _, r := range rs {
		match := r.all ||
			h == r.domain ||
			(r.wildcard && strings.HasSuffix(h, "."+r.domain))
		if match {
			on = !r.skip
		}
	}
	return on
}

// decrypt 按当前的解密规则判断 443 端口上的 host 是否解密; 还没有规则时解密。
func (a *App) decrypt(host string) bool {
	rules := a.mitm.Load()
	return rules == nil || rules.decrypt(host)
}

// compileMITMRules 用于启动时读到的设置: 文件被手动改坏时记进日志, 按默认规则解密全部。
func compileMITMRules(text string) mitmRules {
	rules, err := parseMITMRules(text)
	if err != nil {
		log.Printf("settings: mitm_rules: %v; decrypting every site", err)
		rules, _ = parseMITMRules(defaultMITMRules)
	}
	return rules
}
