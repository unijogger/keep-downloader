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

// 登录后的主页: 没有 h1, 样式名是散列值, 姓名是顶部卡片里的 h2。
func TestProfileSignedIn(t *testing.T) {
	b, err := os.ReadFile("testdata/signed_in.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(b)
	u, _ := url.Parse("https://www.linkedin.com/in/example/")
	parse := func(page string) *Profile { return Parse(strings.NewReader(page), u, CanonicalURL(u)) }

	p := parse(page)
	if p == nil || p.Name != "示例用户" || p.Headline != "工程师 / 开源作者" || p.Location != "中国 浙江省 杭州" ||
		p.Image != "https://media.licdn.com/dms/image/v2/A/profile-displayphoto-shrink_400_400/0/1" {
		t.Fatalf("profile = %+v", p)
	}
	if got := strings.Join(p.Sections, " "); got != "about experience skills" {
		t.Errorf("sections %q", got)
	}
	for _, want := range []string{"构建工具。", "示例公司", "软件工程"} {
		if !strings.Contains(p.HTML, want) {
			t.Errorf("missing %q: %s", want, p.HTML)
		}
	}
	for _, extra := range []string{"动态内容", "其他人", "展开"} {
		if strings.Contains(p.HTML, extra) {
			t.Errorf("unexpected %q", extra)
		}
	}

	// 所在地与「联系方式」写在同一段里。
	inline := strings.Replace(page, `<p>中国 浙江省 杭州</p><p>·</p><p><a `, `<p>中国 浙江省 杭州 · <a `, 1)
	if inline == page {
		t.Fatal("test page changed")
	}
	if p := parse(inline); p == nil || p.Location != "中国 浙江省 杭州" {
		t.Errorf("inline contact link: %+v", p)
	}
	// 带斜杠的职业标题不是人称代词。
	if p := parse(strings.Replace(page, "工程师 / 开源作者", "Designer/Developer", 1)); p == nil || p.Headline != "Designer/Developer" {
		t.Errorf("headline with a slash: %+v", p)
	}
	// 没有头像时不用共同好友的。
	if p := parse(strings.Replace(page, "A/profile-displayphoto", "A/ghost", 1)); p == nil || p.Image != "" {
		t.Errorf("no photo: %+v", p)
	}
	// 「联系方式」是别人的: 认不出是谁的主页。
	if p := parse(strings.ReplaceAll(page, "/in/example/overlay", "/in/other/overlay")); p != nil {
		t.Errorf("another person's card: %+v", p)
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
