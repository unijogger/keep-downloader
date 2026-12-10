package linkedinprofile

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"
)

var slugPattern = regexp.MustCompile(`^[\pL\pM\pN._~-]+$`)

func linkedinHost(host string) bool {
	host = strings.ToLower(host)
	return host == "linkedin.com" || strings.HasSuffix(host, ".linkedin.com")
}

// CanonicalURL 返回个人主页的规范链接。其它 LinkedIn 页面返回空串。
func CanonicalURL(u *url.URL) string {
	if u == nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || !linkedinHost(u.Hostname()) {
		return ""
	}
	slug, ok := strings.CutPrefix(strings.TrimSuffix(u.Path, "/"), "/in/")
	if !ok || slug == "." || slug == ".." || !slugPattern.MatchString(slug) {
		return ""
	}
	return "https://www.linkedin.com/in/" + url.PathEscape(slug) + "/"
}

// Profile 是读到的个人主页。登录后的主页先到的只有顶部卡片, 各个栏目在滚动到附近时才陆续取来,
// 由 AddSections 补进来。
type Profile struct {
	Canonical                       string
	ID                              string // LinkedIn 内部的用户编号, 各栏目靠它认出是谁的; 旧版网页没有
	Name, Headline, Location, Image string
	Sections                        []Section
}

// Section 是主页的一个栏目。
type Section struct {
	Kind  string // profileSections 里的 key
	Title string // 网页上的栏目名, 随界面语言
	HTML  string
}

// HTML 排出可读的正文, 栏目按固定的先后, 与到达的先后无关。
func (p *Profile) HTML() string {
	var out strings.Builder
	fmt.Fprintf(&out, "<article><h1>%s</h1>\n", html.EscapeString(p.Name))
	if p.Image != "" {
		fmt.Fprintf(&out, "<p><img src=\"%s\" alt=\"%s\"></p>\n", html.EscapeString(p.Image), html.EscapeString(p.Name))
	}
	for _, value := range []string{p.Headline, p.Location} {
		if value != "" {
			fmt.Fprintf(&out, "<p>%s</p>\n", html.EscapeString(value))
		}
	}
	for _, kind := range profileSections {
		if s := p.section(kind.key); s != nil {
			fmt.Fprintf(&out, "<section><h2>%s</h2>%s</section>\n", html.EscapeString(s.Title), s.HTML)
		}
	}
	out.WriteString("</article>")
	return out.String()
}

// Titles 是已经读到的栏目的名字, 先后与正文相同。
func (p *Profile) Titles() []string {
	var titles []string
	for _, kind := range profileSections {
		if s := p.section(kind.key); s != nil {
			titles = append(titles, s.Title)
		}
	}
	return titles
}

func (p *Profile) section(kind string) *Section {
	for i := range p.Sections {
		if p.Sections[i].Kind == kind {
			return &p.Sections[i]
		}
	}
	return nil
}

type profileSection struct {
	key, title string
	aliases    []string
}

var profileSections = []profileSection{
	{"about", "About", []string{"关于", "關於", "个人简介", "關於我", "简介"}},
	{"experience", "Experience", []string{"工作经历", "工作經歷", "职业经历", "經歷"}},
	{"education", "Education", []string{"教育经历", "教育經歷", "学历", "學歷"}},
	{"skills", "Skills", []string{"技能", "技能专长", "技能專長"}},
	{"certifications", "Licenses & certifications", []string{"licenses_and_certifications", "certifications", "执照和证书", "證照與認證"}},
	{"projects", "Projects", []string{"项目", "專案"}},
	{"volunteering", "Volunteering", []string{"volunteer_experience", "volunteer experience", "志愿者经历", "志工經歷"}},
	{"languages", "Languages", []string{"语言", "語言"}},
	{"publications", "Publications", []string{"出版物", "出版品"}},
	{"honors", "Honors & awards", []string{"honors_and_awards", "荣誉与奖项", "榮譽與獎項"}},
	{"recommendations", "Recommendations", []string{"推荐信", "推薦"}},
	{"featured", "Featured", []string{"精选", "精選"}},
	{"courses", "Courses", []string{"课程", "課程"}},
	{"patents", "Patents", []string{"专利", "專利"}},
	{"organizations", "Organizations", []string{"组织", "組織"}},
	{"test_scores", "Test scores", []string{"考试成绩", "測驗成績"}},
}

// 登录后的主页, 每个栏目的外层都带着键「cardPrefix + 用户编号 + 栏目」, 如 …refACoAAA…ExperienceTopLevelSection。
// 样式名和界面语言会变, 这个键不变。
const (
	cardPrefix  = "com.linkedin.sdui.profile.card.ref"
	topCardName = "Topcard"
)

// cardKinds 是键里的栏目名的开头。没有列出的不要: 共同点、数据分析这些不是本人的资料, 有的只有本人能看。
var cardKinds = []struct{ prefix, kind string }{
	{"About", "about"}, {"Featured", "featured"}, {"Experience", "experience"}, {"Education", "education"},
	{"Skill", "skills"}, {"Certification", "certifications"}, {"Project", "projects"},
	{"VolunteerExperience", "volunteering"}, {"Language", "languages"}, {"Publication", "publications"},
	{"Honor", "honors"}, {"Recommendation", "recommendations"}, {"Course", "courses"}, {"Patent", "patents"},
	{"Organization", "organizations"}, {"TestScore", "test_scores"},
}

// cardKind 认出键里的栏目名是 name 的卡片 n 是什么栏目: 先看键, 再看标题; 不是要读的栏目时返回空串。
func cardKind(name string, n *html.Node) string {
	for _, card := range cardKinds {
		if strings.HasPrefix(name, card.prefix) {
			return card.kind
		}
	}
	if kind := sectionKind([]string{textOf(find(n, func(n *html.Node) bool { return isHeading(n, "2") }))}); kind != nil {
		return kind.key
	}
	return ""
}

// Owns 判断 body 里有没有属于这个人的栏目。
func (p *Profile) Owns(body []byte) bool {
	return p.ID != "" && bytes.Contains(body, []byte(cardPrefix+p.ID))
}

// AddSections 把 root 里属于这个人的栏目补进来, 返回有没有新内容。同一栏目再次出现时留下内容多的。
func (p *Profile) AddSections(root *html.Node, base *url.URL) bool {
	if p.ID == "" {
		return false
	}
	changed := false
	for n := range root.Descendants() {
		if name, ok := strings.CutPrefix(attr(n, "componentkey"), cardPrefix+p.ID); ok {
			if kind := cardKind(name, n); kind != "" {
				changed = p.addSection(kind, n, base, true) || changed
			}
		}
	}
	return changed
}

// Unread 列出 root 里有哪些栏目没有读, 写进日志, 用来发现漏认的: 栏目的标题, 后面是键里的栏目名。
func (p *Profile) Unread(root *html.Node) []string {
	var unread []string
	titles := p.Titles()
	for n := range root.Descendants() {
		if n.Type != html.ElementNode || !isHeading(n, "2") {
			continue
		}
		title := textOf(n)
		if title == "" || slices.Contains(titles, title) {
			continue
		}
		for parent := range n.Ancestors() {
			if name, ok := strings.CutPrefix(attr(parent, "componentkey"), cardPrefix+p.ID); ok {
				title += "[" + name + "]"
				break
			}
		}
		unread = append(unread, title)
	}
	return unread
}

// Merge 把重新读到的同一个人的主页并进来, 返回有没有变化; 这次没读到的保留原来的。
func (p *Profile) Merge(q *Profile) bool {
	changed := false
	for _, f := range []struct{ old, new *string }{
		{&p.Name, &q.Name}, {&p.Headline, &q.Headline}, {&p.Location, &q.Location}, {&p.Image, &q.Image}, {&p.ID, &q.ID},
	} {
		if *f.new != "" && *f.new != *f.old {
			*f.old, changed = *f.new, true
		}
	}
	for _, s := range q.Sections {
		changed = p.put(s) || changed
	}
	return changed
}

// put 放进一个栏目; 已经有时留下内容多的。
func (p *Profile) put(s Section) bool {
	old := p.section(s.Kind)
	if old == nil {
		p.Sections = append(p.Sections, s)
		return true
	}
	if len(s.HTML) <= len(old.HTML) {
		return false
	}
	*old = s
	return true
}

// addSection 放进一个栏目; card 表示来自登录后的主页。
func (p *Profile) addSection(kind string, n *html.Node, base *url.URL, card bool) bool {
	heading := find(n, func(n *html.Node) bool { return isHeading(n, "2") })
	title := textOf(heading)
	if textOf(n) == title {
		return false // 还没有取来内容的占位
	}
	if title == "" {
		for _, s := range profileSections {
			if s.key == kind {
				title = s.title
			}
		}
	}
	var b strings.Builder
	if card {
		writeCard(&b, n, heading, base, kind != "about" && kind != "featured")
	} else {
		writeSection(&b, n, heading, base)
	}
	return b.Len() > 0 && p.put(Section{Kind: kind, Title: title, HTML: b.String()})
}

// fullList 认出「显示全部」的链接: /in/<用户>/details/<栏目>/。
var fullList = regexp.MustCompile(`^/in/[^/]+/details/[^/]+/?$`)

// writeCard 写出登录后的主页的一个栏目。网页里一层层的 div 和包住整段的链接只为排版, 都去掉, 留下
// 段落、列表与文字里的链接。entries 表示栏目由条目组成, 每条的第一段 (职位、学校) 作小标题。
func writeCard(b *strings.Builder, n, heading *html.Node, base *url.URL, entries bool) {
	first := entries // 下一段是条目的第一段
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type != html.ElementNode || n == heading {
			return
		}
		if n.Data == "hr" || n.Data == "li" || strings.HasPrefix(attr(n, "componentkey"), "entity-collection-item") {
			first = entries
		}
		// 有的 div 只因为点了会弹出说明才标成按钮, 里面是正文。
		if excluded(n) && n.Data != "div" {
			return
		}
		var link *url.URL
		if n.Data == "a" {
			if link = safeURL(base, attr(n, "href")); link != nil && fullList.MatchString(link.Path) {
				return
			}
		}
		if find(n, isBlock) != nil {
			list := n.Data == "ul" || n.Data == "ol" || n.Data == "li"
			if list && textOf(n) == "" {
				return
			}
			if list {
				fmt.Fprintf(b, "<%s>", n.Data)
			}
			for child := range n.ChildNodes() {
				if child.Type == html.TextNode && strings.TrimSpace(child.Data) != "" {
					fmt.Fprintf(b, "<p>%s</p>\n", html.EscapeString(strings.TrimSpace(child.Data)))
				}
				walk(child)
			}
			if list {
				fmt.Fprintf(b, "</%s>\n", n.Data)
			}
			return
		}
		// 里面没有更小的段落, 这就是一段。
		if textOf(n) == "" {
			return
		}
		var text strings.Builder
		if link != nil && !linkedinHost(link.Hostname()) {
			writeSection(&text, n, nil, base)
		} else {
			for child := range n.ChildNodes() {
				writeSection(&text, child, nil, base)
			}
		}
		s := strings.TrimSpace(text.String())
		if s == "" && find(n, isSkillsLink) != nil {
			s = html.EscapeString(textOf(n))
		}
		if s == "" {
			return
		}
		tag := "p"
		if n.Data == "li" {
			tag = "li"
		} else if first {
			tag = "h3"
		}
		first = false
		fmt.Fprintf(b, "<%s>%s</%s>\n", tag, s, tag)
	}
	walk(n)
}

// isSkillsLink 认出经历下面列出所用技能的链接, 如「Git、React 等 6 项技能」。
func isSkillsLink(n *html.Node) bool {
	return n.Data == "a" && strings.Contains(attr(n, "href"), "/skill-associations-details")
}

// isBlock 判断节点是不是自成一段。
func isBlock(n *html.Node) bool {
	return slices.Contains([]string{"div", "p", "ul", "ol", "li", "section", "h1", "h2", "h3", "h4"}, n.Data)
}

func attr(n *html.Node, key string) string {
	if n == nil {
		return ""
	}
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	return slices.Contains(strings.Fields(attr(n, "class")), class)
}

func find(root *html.Node, matches func(*html.Node) bool) *html.Node {
	for n := range root.Descendants() {
		if n.Type == html.ElementNode && matches(n) {
			return n
		}
	}
	return nil
}

func textOf(n *html.Node) string {
	if n == nil {
		return ""
	}
	var text strings.Builder
	for child := range n.Descendants() {
		if child.Type == html.TextNode {
			text.WriteString(child.Data)
		}
	}
	return strings.Join(strings.Fields(text.String()), " ")
}

func safeURL(base *url.URL, raw string) *url.URL {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	u, err := base.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil
	}
	return u
}

func isHeading(n *html.Node, level string) bool {
	return n.Data == "h"+level || (attr(n, "role") == "heading" && attr(n, "aria-level") == level)
}

func isSectionAnchor(n *html.Node) bool {
	key := attr(n, "componentkey")
	return strings.HasPrefix(key, "profile_") && strings.Contains(key, "_top_anchor")
}

func enclosingSection(n *html.Node) *html.Node {
	if !isSectionAnchor(n) {
		return n
	}
	for next := n.NextSibling; next != nil; next = next.NextSibling {
		if next.Type != html.ElementNode {
			continue
		}
		if !isSectionAnchor(next) && find(next, func(node *html.Node) bool { return isHeading(node, "2") }) != nil {
			return next
		}
		break
	}
	for parent := range n.Ancestors() {
		if parent.Data == "section" {
			return parent
		}
	}
	return n.Parent
}

func isSectionVisible(n *html.Node) bool {
	if excluded(n) {
		return false
	}
	for ancestor := range n.Ancestors() {
		if excluded(ancestor) {
			return false
		}
	}
	anchors := 0
	for child := range n.Descendants() {
		if isSectionAnchor(child) {
			anchors++
			if anchors > 1 {
				return false
			}
		}
	}
	return true
}

// headingCount 是栏目标题后面的条数, 如「技能 (58)」。
var headingCount = regexp.MustCompile(`\s*[(（]\d+[)）]$`)

func sectionKind(markers []string) *profileSection {
	for _, marker := range markers {
		label := headingCount.ReplaceAllString(strings.ToLower(marker), "")
		key := strings.TrimSuffix(strings.TrimPrefix(label, "profile_"), "-section")
		key, _, _ = strings.Cut(key, "_top_anchor")
		key = strings.ReplaceAll(key, "-", "_")
		for _, section := range profileSections {
			if key == section.key || label == strings.ToLower(section.title) ||
				slices.Contains(section.aliases, key) || slices.Contains(section.aliases, label) {
				return &section
			}
		}
	}
	return nil
}

func excluded(n *html.Node) bool {
	if slices.Contains([]string{"script", "style", "template", "noscript", "svg", "img", "iframe", "button", "input", "form", "nav", "aside", "footer", "dialog"}, n.Data) ||
		slices.Contains([]string{"button", "menu", "tablist", "dialog"}, attr(n, "role")) {
		return true
	}
	return slices.ContainsFunc(n.Attr, func(a html.Attribute) bool { return a.Key == "hidden" })
}

func writeSection(b *strings.Builder, n, heading *html.Node, base *url.URL) {
	if n.Type == html.TextNode {
		b.WriteString(html.EscapeString(n.Data))
		return
	}
	if n.Type != html.ElementNode || n == heading || excluded(n) {
		return
	}
	if attr(n, "aria-hidden") == "true" {
		for next := n.NextSibling; next != nil; next = next.NextSibling {
			if next.Type != html.ElementNode {
				continue
			}
			if (hasClass(next, "visually-hidden") || hasClass(next, "sr-only")) && textOf(next) == textOf(n) {
				return
			}
			break
		}
	}
	if n.Data == "br" {
		b.WriteString("<br>")
		return
	}
	tag, attributes := "", ""
	switch n.Data {
	case "div", "p", "ul", "ol", "li", "dl", "dt", "dd", "strong", "em", "time", "blockquote":
		tag = n.Data
	case "h1", "h2", "h3", "h4", "h5", "h6":
		tag = "h3"
	case "a":
		if u := safeURL(base, attr(n, "href")); u != nil {
			if linkedinHost(u.Hostname()) {
				for _, segment := range strings.Split(u.Path, "/") {
					if slices.Contains([]string{"details", "overlay", "login", "signup", "authwall", "checkpoint"}, segment) {
						return
					}
				}
			}
			tag = "a"
			attributes = ` href="` + html.EscapeString(u.String()) + `"`
		}
	}
	if attr(n, "role") == "heading" {
		tag = "h3"
	}
	if tag == "time" && attr(n, "datetime") != "" {
		attributes = ` datetime="` + html.EscapeString(attr(n, "datetime")) + `"`
	}
	if tag != "" {
		fmt.Fprintf(b, "<%s%s>", tag, attributes)
	}
	for child := range n.ChildNodes() {
		writeSection(b, child, heading, base)
	}
	if tag != "" {
		fmt.Fprintf(b, "</%s>", tag)
	}
}

func stringField(value any) string {
	s, _ := value.(string)
	return strings.TrimSpace(s)
}

func findPerson(root *html.Node, base *url.URL, canonical, name string) map[string]any {
	var exact, byName map[string]any
	var visit func(any)
	visit = func(value any) {
		switch data := value.(type) {
		case []any:
			for _, entry := range data {
				visit(entry)
			}
		case map[string]any:
			types, ok := data["@type"].([]any)
			if !ok {
				types = []any{data["@type"]}
			}
			for _, item := range types {
				if kind := stringField(item); kind != "Person" && kind != "https://schema.org/Person" {
					continue
				}
				personURL := stringField(data["url"])
				if personURL == "" {
					personURL = stringField(data["@id"])
				}
				if CanonicalURL(safeURL(base, personURL)) == canonical {
					exact = data
				} else if name != "" && stringField(data["name"]) == name && personURL == "" {
					byName = data
				}
			}
			visit(data["@graph"])
			visit(data["mainEntity"])
		}
	}
	for n := range root.Descendants() {
		if n.Data == "script" && attr(n, "type") == "application/ld+json" && n.FirstChild != nil {
			var data any
			if json.Unmarshal([]byte(n.FirstChild.Data), &data) == nil {
				visit(data)
			}
		}
	}
	if exact != nil {
		return exact
	}
	return byName
}

// contactOwner 是「联系方式」链接指向谁的主页; 别的链接返回空串。
func contactOwner(n *html.Node, base *url.URL) string {
	if n.Data != "a" {
		return ""
	}
	u := safeURL(base, attr(n, "href"))
	if u == nil {
		return ""
	}
	path, ok := strings.CutSuffix(strings.TrimSuffix(u.Path, "/"), "/overlay/contact-info")
	if !ok {
		return ""
	}
	return CanonicalURL(&url.URL{Scheme: u.Scheme, Host: u.Host, Path: path})
}

// pronouns 是姓名旁边的人称代词, 如 He/Him。
var pronouns = regexp.MustCompile(`(?i)^(he|she|they|他|她|他们)/\pL+(/\pL+)?$`)

// ParseTopCard 读出登录后的主页顶部的卡片: 姓名、职业标题、所在地与头像。root 里没有时返回 nil。
func ParseTopCard(root *html.Node, base *url.URL, canonical string) *Profile {
	card := find(root, func(n *html.Node) bool {
		key := attr(n, "componentkey")
		return strings.HasPrefix(key, cardPrefix) && strings.HasSuffix(key, topCardName) && textOf(n) != ""
	})
	if card == nil {
		return nil
	}
	p := &Profile{Canonical: canonical}
	p.ID = strings.TrimSuffix(strings.TrimPrefix(attr(card, "componentkey"), cardPrefix), topCardName)
	// 卡片里的先后: 背景图、头像、姓名、代词、「· 2 度」、职业标题、公司与学校、所在地、「·」、联系方式。
	// 所在地是「·」前面的一段, 没有「·」就是没有填。共同好友的头像在姓名后面。
	var lines []string
	for n := range card.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		if p.Name == "" {
			switch {
			case isHeading(n, "1") || isHeading(n, "2"):
				p.Name = textOf(n)
			case n.Data == "img" && p.Image == "":
				// 带「开放求职」边框的头像是 framedphoto。
				if src := attr(n, "src"); strings.Contains(src, "/profile-displayphoto") || strings.Contains(src, "/profile-framedphoto") {
					p.Image = photoURL(base, src)
				}
			}
			continue
		}
		if owner := contactOwner(n, base); owner != "" {
			p.Canonical = owner // 站内的链接常用内部编号代替用户名, 以这里的为准
			break
		}
		if n.Data != "p" || p.Location != "" {
			continue
		}
		switch text := textOf(n); {
		case text == "·" && len(lines) > 1:
			p.Location = lines[len(lines)-1]
		case text != "" && !strings.HasPrefix(text, "·") && !pronouns.MatchString(text):
			lines = append(lines, text)
		}
	}
	if p.Name == "" {
		return nil
	}
	if len(lines) > 0 {
		p.Headline = lines[0]
	}
	return p
}

// photoURL 是头像的地址; 不在 LinkedIn 图片域名下的不要。
func photoURL(base *url.URL, raw string) string {
	if u := safeURL(base, raw); u != nil && (u.Hostname() == "licdn.com" || strings.HasSuffix(u.Hostname(), ".licdn.com")) {
		return u.String()
	}
	return ""
}

// embedded 取出网页里内嵌的流式数据, 内容与网页相同: <script>window.__como_rehydration__ = ["…", "…"]</script>。
func embedded(root *html.Node) *html.Node {
	for n := range root.Descendants() {
		if n.Type != html.ElementNode || n.Data != "script" || n.FirstChild == nil {
			continue
		}
		_, data, ok := strings.Cut(n.FirstChild.Data, "__como_rehydration__")
		if !ok {
			continue
		}
		var chunks []string
		data = strings.TrimLeft(data, " =\n\t")
		if json.NewDecoder(strings.NewReader(data)).Decode(&chunks) == nil {
			return ParseFlight([]byte(strings.Join(chunks, "")))
		}
	}
	return nil
}

// parseSignedIn 读登录后的主页。网页里缺的, 从内嵌的数据里补。
func parseSignedIn(root *html.Node, base *url.URL, canonical string) *Profile {
	p := ParseTopCard(root, base, canonical)
	if p == nil || p.Headline == "" || p.Location == "" || p.Image == "" {
		if data := embedded(root); data != nil {
			q := ParseTopCard(data, base, canonical)
			if p == nil {
				p = q
			} else if q != nil && q.ID == p.ID {
				p.Headline, p.Location, p.Image = cmp.Or(p.Headline, q.Headline), cmp.Or(p.Location, q.Location), cmp.Or(p.Image, q.Image)
			}
			if p != nil {
				p.AddSections(data, base)
			}
		}
	}
	if p != nil {
		p.AddSections(root, base)
	}
	return p
}

// Parse 从主页响应提取资料栏目，找不到当前主页的身份时返回 nil。
func Parse(reader io.Reader, base *url.URL, canonical string) *Profile {
	root, err := html.Parse(reader)
	if err != nil {
		return nil
	}
	if declared := find(root, func(n *html.Node) bool { return n.Data == "link" && attr(n, "rel") == "canonical" }); declared != nil {
		if other := CanonicalURL(safeURL(base, attr(declared, "href"))); other != "" && other != canonical {
			return nil
		}
	}
	if p := parseSignedIn(root, base, canonical); p != nil {
		return p
	}
	main := find(root, func(n *html.Node) bool { return n.Data == "main" || attr(n, "role") == "main" })
	if main == nil {
		return nil
	}
	p := &Profile{Canonical: canonical}
	for n := range main.Descendants() {
		if n.Type != html.ElementNode || (n.Data != "section" && !isSectionAnchor(n)) {
			continue
		}
		section := enclosingSection(n)
		if section == main || !isSectionVisible(section) {
			continue
		}
		heading := find(section, func(n *html.Node) bool { return isHeading(n, "2") })
		label := textOf(heading)
		markers := []string{attr(n, "componentkey"), attr(section, "id")}
		for child := range section.ChildNodes() {
			if child.Type == html.ElementNode {
				markers = append(markers, attr(child, "id"), attr(child, "componentkey"))
			}
		}
		markers = append(markers, strings.Fields(attr(section, "class"))...)
		kind := sectionKind(append(markers, label))
		if kind != nil && p.section(kind.key) == nil {
			p.addSection(kind.key, section, base, false)
		}
	}

	p.Name = textOf(find(main, func(n *html.Node) bool {
		return n.Data == "h1" && (hasClass(n, "top-card-layout__title") || hasClass(n, "text-heading-xlarge")) ||
			n.Data == "p" && attr(n.Parent, "data-view-name") == "profile-top-card-verified-badge"
	}))
	if p.Name == "" && len(p.Sections) > 0 {
		p.Name = textOf(find(main, func(n *html.Node) bool { return isHeading(n, "1") }))
	}
	person := findPerson(root, base, canonical, p.Name)
	if p.Name == "" {
		p.Name = stringField(person["name"])
	}
	if p.Name == "" {
		return nil
	}
	p.Headline = textOf(find(main, func(n *html.Node) bool {
		return hasClass(n, "top-card-layout__headline") || attr(n, "data-view-name") == "profile-top-card-headline" ||
			hasClass(n, "text-body-medium") && hasClass(n.Parent, "pv-text-details__left-panel")
	}))
	if p.Headline == "" {
		p.Headline = stringField(person["jobTitle"])
	}
	if p.Location == "" {
		p.Location = textOf(find(main, func(n *html.Node) bool {
			return hasClass(n, "top-card__subline-item") || attr(n, "data-view-name") == "profile-top-card-location" ||
				hasClass(n, "text-body-small") && hasClass(n, "t-black--light") && hasClass(n.Parent, "pv-text-details__left-panel")
		}))
	}
	if p.Location == "" {
		p.Location = stringField(person["address"])
		if addr, ok := person["address"].(map[string]any); ok {
			var parts []string
			for _, key := range []string{"addressLocality", "addressRegion", "addressCountry"} {
				if part := stringField(addr[key]); part != "" {
					parts = append(parts, part)
				}
			}
			p.Location = strings.Join(parts, ", ")
		}
	}
	photo := find(main, func(n *html.Node) bool {
		return n.Data == "img" && (hasClass(n, "top-card-layout__entity-image") ||
			hasClass(n, "pv-top-card-profile-picture__image") || attr(n.Parent, "data-view-name") == "profile-top-card-member-image")
	})
	var images []string
	if photo != nil {
		images = append(images, attr(photo, "src"), attr(photo, "data-delayed-url"))
	}
	images = append(images, stringField(person["image"]))
	if image, ok := person["image"].(map[string]any); ok {
		images = append(images, stringField(image["url"]))
	}
	for _, raw := range images {
		if p.Image = photoURL(base, raw); p.Image != "" {
			break
		}
	}

	if about := stringField(person["description"]); about != "" && p.section("about") == nil {
		title := "About"
		if doc := find(root, func(n *html.Node) bool { return n.Data == "html" }); strings.HasPrefix(attr(doc, "lang"), "zh") {
			title = "关于"
		}
		p.Sections = append(p.Sections, Section{Kind: "about", Title: title, HTML: "<p>" + html.EscapeString(about) + "</p>"})
	}
	return p
}
