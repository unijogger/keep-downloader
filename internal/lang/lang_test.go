package lang

import "testing"

func TestNormalize(t *testing.T) {
	for tag, want := range map[string]string{
		"zh-Hans-CN": Chinese, "zh_CN.UTF-8": Chinese, "zh-TW": Chinese, "ZH": Chinese,
		"en-US": English, "en_CA.UTF-8": English, "fr-FR": English, "ja": English,
		"": "", "C": "", "POSIX": "", "C.UTF-8": "",
	} {
		if got := Normalize(tag); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", tag, got, want)
		}
	}
}

func TestT(t *testing.T) {
	t.Cleanup(func() { Set(Chinese) })
	if Get() != Chinese || T("中", "en") != "中" {
		t.Fatal("default language is not Chinese")
	}
	Set(English)
	if Get() != English || T("中", "en") != "en" {
		t.Error("English not applied")
	}
	Set("fr")
	if Get() != Chinese {
		t.Error("unknown language should fall back to Chinese")
	}
}

func TestParseAppleLanguages(t *testing.T) {
	out := "(\n    \"en-CA\",\n    \"zh-Hans-CA\"\n)\n"
	if got := parseAppleLanguages(out); got != "en-CA" {
		t.Errorf("got %q", got)
	}
	if got := parseAppleLanguages("(\n    \"zh-Hans-CN\"\n)\n"); got != "zh-Hans-CN" {
		t.Errorf("got %q", got)
	}
	if got := parseAppleLanguages(""); got != "" {
		t.Errorf("got %q", got)
	}
}
