package lang

import "os/exec"

// systemTags 是 macOS 的首选语言: 先看「语言与地区」里为本程序单独选的语言, 再看系统的。
// 从访达打开的程序没有 LANG 之类的环境变量, 只能从偏好设置里读。
func systemTags() []string {
	var tags []string
	for _, domain := range []string{"io.github.unijogger.keep-downloader", "-g"} {
		out, err := exec.Command("defaults", "read", domain, "AppleLanguages").Output()
		if err == nil {
			if tag := parseAppleLanguages(string(out)); tag != "" {
				tags = append(tags, tag)
			}
		}
	}
	return tags
}
