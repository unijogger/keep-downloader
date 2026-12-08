package lang

import "golang.org/x/sys/windows"

// systemTags 是 Windows 的显示语言, 如 zh-CN、en-US。
func systemTags() []string {
	tags, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil {
		return nil
	}
	return tags
}
