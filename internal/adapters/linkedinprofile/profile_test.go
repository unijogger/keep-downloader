package linkedinprofile

import (
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestProfileSections(t *testing.T) {
	f, err := os.Open("testdata/profile.html")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	u, _ := url.Parse("https://cn.linkedin.com:443/in/example/?trk=example")
	canonical := CanonicalURL(u)
	if canonical != "https://www.linkedin.com/in/example/" {
		t.Fatalf("canonical URL = %q", canonical)
	}
	p := Parse(f, u, canonical)
	if p == nil || p.Name != "示例用户" || p.Headline != "工程师" || p.Location != "上海, 中国" {
		t.Fatalf("profile = %+v", p)
	}
	last := -1
	for _, title := range []string{"关于", "工作经历", "教育经历", "技能"} {
		i := strings.Index(p.HTML, "<h2>"+title+"</h2>")
		if i <= last {
			t.Errorf("missing or out-of-order section %q", title)
		}
		last = i
	}
	if strings.Count(p.HTML, "示例公司") != 1 || !strings.Contains(p.HTML, "<ul><li>高级工程师") ||
		!strings.Contains(p.HTML, `<time datetime="2024-01">`) || !strings.Contains(p.HTML, "工具 &amp; 开源软件。<br>") {
		t.Errorf("profile formatting lost: %s", p.HTML)
	}
	for _, extra := range []string{"其他人", "推荐的人", "展开按钮", "显示所有经历", "结构化简介"} {
		if strings.Contains(p.HTML, extra) {
			t.Errorf("unexpected profile content %q", extra)
		}
	}
}

func TestProfileRejectsLoginAndMismatchedIdentity(t *testing.T) {
	u, _ := url.Parse("https://www.linkedin.com/in/example/")
	for _, document := range []string{
		`<main><h1>Sign in</h1><form><label>Email</label></form></main>`,
		`<link rel="canonical" href="/in/other/"><main><h1 class="top-card-layout__title">Other</h1></main>`,
	} {
		if p := Parse(strings.NewReader(document), u, CanonicalURL(u)); p != nil {
			t.Fatalf("unexpected profile %+v", p)
		}
	}
}
