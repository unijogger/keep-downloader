// Package lang 是独立程序的界面语言: 简体中文或英文。
//
// 界面上看得到的提示 (错误、进度、默认标题) 用 T 同时写出中英文, 按当前语言取一个。
// 独立程序启动时按设置或系统语言调用 Set; 插件模式不调用, 保持中文, 与宿主一致。
// 只写给维护者看的日志不翻译。
package lang

import (
	"strings"
	"sync/atomic"
)

const (
	Chinese = "zh"
	English = "en"
)

var english atomic.Bool

// Set 设置当前语言; 不是 English 的一律按中文。
func Set(l string) { english.Store(l == English) }

// Get 返回当前语言。
func Get() string {
	if english.Load() {
		return English
	}
	return Chinese
}

// T 按当前语言返回中文或英文的写法。
func T(zh, en string) string {
	if english.Load() {
		return en
	}
	return zh
}

// Normalize 把语言标签 (如 zh-Hans-CN、zh_CN.UTF-8、en-US) 归为 Chinese 或 English;
// 认不出的 (空、C、POSIX) 返回空串。中文以外的语言都用英文。
func Normalize(tag string) string {
	tag = strings.ToLower(strings.TrimSpace(tag))
	if i := strings.IndexAny(tag, ".@"); i >= 0 {
		tag = tag[:i]
	}
	switch {
	case tag == "" || tag == "c" || tag == "posix":
		return ""
	case tag == "zh" || strings.HasPrefix(tag, "zh-") || strings.HasPrefix(tag, "zh_"):
		return Chinese
	}
	return English
}

// System 返回系统的界面语言; 认不出时用英文: 看不懂中文的人更难在中文界面里找到语言设置。
func System() string {
	for _, tag := range systemTags() {
		if l := Normalize(tag); l != "" {
			return l
		}
	}
	return English
}

// parseAppleLanguages 解析 defaults read 输出的 AppleLanguages 列表, 返回第一个语言。
//
//	(
//	    "en-CA",
//	    "zh-Hans-CA"
//	)
func parseAppleLanguages(out string) string {
	for _, line := range strings.Split(out, "\n") {
		s := strings.Trim(strings.TrimSpace(line), `",`)
		if s != "" && s != "(" && s != ")" {
			return s
		}
	}
	return ""
}
