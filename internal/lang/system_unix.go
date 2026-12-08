//go:build !darwin && !windows

package lang

import (
	"os"
	"strings"
)

// systemTags 按 gettext 的先后读环境变量: LANGUAGE 是以冒号分隔的列表, 取第一个。
func systemTags() []string {
	var tags []string
	if v := os.Getenv("LANGUAGE"); v != "" {
		tags = append(tags, strings.Split(v, ":")[0])
	}
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" {
			tags = append(tags, v)
		}
	}
	return tags
}
