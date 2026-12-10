package linkedinprofile

import (
	"encoding/json"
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
	page := p.HTML()
	last := -1
	for _, title := range []string{"关于", "工作经历", "教育经历", "技能"} {
		i := strings.Index(page, "<h2>"+title+"</h2>")
		if i <= last {
			t.Errorf("missing or out-of-order section %q", title)
		}
		last = i
	}
	if strings.Count(page, "示例公司") != 1 || !strings.Contains(page, "<ul><li>高级工程师") ||
		!strings.Contains(page, `<time datetime="2024-01">`) || !strings.Contains(page, "工具 &amp; 开源软件。<br>") {
		t.Errorf("profile formatting lost: %s", page)
	}
	for _, extra := range []string{"其他人", "推荐的人", "展开按钮", "显示所有经历", "结构化简介"} {
		if strings.Contains(page, extra) {
			t.Errorf("unexpected profile content %q", extra)
		}
	}
}

const (
	signedInHeadline = "工程师 / 开源作者"
	signedInLocation = "中国 浙江省 杭州"
)

// 登录后的主页: 没有 h1, 样式名是散列值, 靠栏目的键认出顶部卡片与各个栏目。
func TestProfileSignedIn(t *testing.T) {
	page := string(readFile(t, "signed_in.html"))
	u, _ := url.Parse("https://www.linkedin.com/in/example/")
	parse := func(page string) *Profile { return Parse(strings.NewReader(page), u, CanonicalURL(u)) }

	p := parse(page)
	if p == nil || p.ID != "ACoAAEXAMPLE1" || p.Name != "示例用户" || p.Headline != signedInHeadline || p.Location != signedInLocation ||
		p.Image != "https://media.licdn.com/dms/image/v2/A/profile-displayphoto-shrink_400_400/0/1" {
		t.Fatalf("profile = %+v", p)
	}
	// 经历还只是占位; 技能的键认不出, 靠标题。
	if got := strings.Join(p.Titles(), " "); got != "关于 技能 (58)" {
		t.Errorf("sections %q", got)
	}
	for _, want := range []string{"<p>构建工具。<br>第二行。</p>", "<h3>软件工程</h3>"} {
		if !strings.Contains(p.HTML(), want) {
			t.Errorf("missing %q: %s", want, p.HTML())
		}
	}
	for _, extra := range []string{"动态内容", "其他人", "展开", "显示全部"} {
		if strings.Contains(p.HTML(), extra) {
			t.Errorf("unexpected %q", extra)
		}
	}

	// 用内部编号打开的, 换成用户名的地址。
	byID, _ := url.Parse("https://www.linkedin.com/in/ACoAAEXAMPLE1/")
	if p := Parse(strings.NewReader(page), byID, CanonicalURL(byID)); p == nil || p.Canonical != "https://www.linkedin.com/in/example/" {
		t.Errorf("opened by id: %+v", p)
	}
	// 带斜杠的职业标题不是人称代词。
	if p := parse(strings.Replace(page, signedInHeadline, "Designer/Developer", 1)); p == nil || p.Headline != "Designer/Developer" {
		t.Errorf("headline with a slash: %+v", p)
	}
	// 没有填所在地时不拿公司顶替; 没有头像时不用共同好友的。
	if p := parse(strings.Replace(page, "<p>"+signedInLocation+"</p><p>·</p>", "", 1)); p == nil || p.Location != "" {
		t.Errorf("no location: %+v", p)
	}
	if p := parse(strings.Replace(page, "A/profile-displayphoto", "A/ghost", 1)); p == nil || p.Image != "" {
		t.Errorf("no photo: %+v", p)
	}
	// 网页里没有顶部卡片时, 从内嵌的数据里读。
	chunks, _ := json.Marshal([]string{string(readFile(t, "screen.flight")[:900]), string(readFile(t, "screen.flight")[900:])})
	if p := parse(`<html><body><main></main><script>window.__como_rehydration__ = ` + string(chunks) + `;</script></body></html>`); p == nil ||
		p.Name != "示例用户" || p.Location != signedInLocation {
		t.Errorf("embedded data: %+v", p)
	}
}

// 从站内点进主页, 再滚动取来栏目: 都是流式格式。
func TestProfileFlight(t *testing.T) {
	u, _ := url.Parse("https://www.linkedin.com/in/example/")
	p := ParseTopCard(ParseFlight(readFile(t, "screen.flight")), u, CanonicalURL(u))
	if p == nil || p.ID != "ACoAAEXAMPLE1" || p.Name != "示例用户" || p.Headline != signedInHeadline || p.Location != signedInLocation ||
		p.Image != "https://media.licdn.com/dms/image/v2/A/profile-displayphoto-scale_400_400/0/1" {
		t.Fatalf("profile = %+v", p)
	}

	body := readFile(t, "section.flight")
	section := ParseFlight(body)
	if !p.Owns(body) || !p.AddSections(section, u) || p.AddSections(section, u) {
		t.Error("sections should be new once")
	}
	if got := strings.Join(p.Titles(), " "); got != "工作经历 教育经历" {
		t.Errorf("sections %q", got)
	}
	want := `<section><h2>工作经历</h2><h3>高级工程师</h3>
<p>$示例公司</p>
<p>负责存储。
注意: 5 行说明 &amp; 数字 $100。</p>
<h3>工程师</h3>
<p>$示例公司</p>
</section>
<section><h2>教育经历</h2><h3>示例大学</h3>
<p>2010 – 2014</p>
<h3>示例中学</h3>
</section>
</article>`
	if got := p.HTML(); !strings.HasSuffix(got, want) {
		t.Errorf("page: %s", got)
	}

	other := &Profile{ID: "ACoAAEXAMPLE2"}
	if other.Owns(body) || other.AddSections(section, u) {
		t.Error("another person's sections were added")
	}
}

// 坏的、成环的数据不崩溃, 也不会停不下来。
func TestFlightMalformed(t *testing.T) {
	for _, data := range []string{
		"", "0", "0:", ":\n", "0:T", "0:Tzz,abc", "0:T-1,abc", "0:Tffffffff,abc", "0:{", `0:["$","div",null]`,
		`0:["$","div",null,"$1"]`, `0:["$",null,null,null]`, `0:["$0","$0","$0"]`, `0:["$","p",null,{"children":["$L0","$0:props:children:9:x"]}]`,
		"0:" + strings.Repeat("[", 9000) + strings.Repeat("]", 9000),
	} {
		if ParseFlight([]byte(data)) == nil {
			t.Errorf("%.40q: no root", data)
		}
	}
}

func readFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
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
