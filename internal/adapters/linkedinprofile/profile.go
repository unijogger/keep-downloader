package linkedinprofile

import (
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

// Profile 保存个人主页的元数据和构建好的可读正文。
type Profile struct {
	Name, Headline, Location, Image, HTML string

	Sections []string // 正文里有哪些栏目, 如 about、experience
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

// topCard 是登录后的主页顶部的卡片。这种网页没有 h1, 样式名是每次构建都变的散列值, 能认的只有
// 指向本人「联系方式」的链接: 离它最近、含有 h2 的上层里, 唯一的 h2 就是姓名。
type topCard struct {
	name, contact *html.Node
}

func findTopCard(main *html.Node, base *url.URL, canonical string) *topCard {
	contact := find(main, func(n *html.Node) bool {
		if n.Data != "a" {
			return false
		}
		u := safeURL(base, attr(n, "href"))
		if u == nil {
			return false
		}
		path, ok := strings.CutSuffix(strings.TrimSuffix(u.Path, "/"), "/overlay/contact-info")
		return ok && CanonicalURL(&url.URL{Scheme: u.Scheme, Host: u.Host, Path: path}) == canonical
	})
	if contact == nil {
		return nil
	}
	for parent := range contact.Ancestors() {
		var headings []*html.Node
		for n := range parent.Descendants() {
			if n.Type == html.ElementNode && isHeading(n, "2") {
				headings = append(headings, n)
			}
		}
		if len(headings) == 1 && textOf(headings[0]) != "" {
			return &topCard{name: headings[0], contact: contact}
		}
		if len(headings) > 0 || parent == main {
			break
		}
	}
	return nil
}

// pronouns 是姓名旁边的人称代词, 如 He/Him。
var pronouns = regexp.MustCompile(`(?i)^(he|she|they|他|她|他们)/\pL+(/\pL+)?$`)

// details 取出姓名与「联系方式」之间的几段文字: 第一段是职业标题, 最后一段是所在地, 中间可能有公司与学校。
// 人称代词和「· 2 度」这样的人脉关系不算。
func (c *topCard) details(main *html.Node) (headline, location string) {
	var lines []string
	after := false
	for n := range main.Descendants() {
		if n == c.contact {
			break
		}
		if n == c.name {
			after = true
		}
		if !after || n.Type != html.ElementNode || n.Data != "p" {
			continue
		}
		text := textOf(n)
		if slices.Contains(slices.Collect(c.contact.Ancestors()), n) {
			text, _, _ = strings.Cut(text, textOf(c.contact))
		} else if strings.HasPrefix(text, "·") {
			continue
		}
		if text = strings.Trim(text, " ·"); text != "" && !pronouns.MatchString(text) {
			lines = append(lines, text)
		}
	}
	if len(lines) > 0 {
		headline = lines[0]
	}
	if len(lines) > 1 {
		location = lines[len(lines)-1]
	}
	return headline, location
}

// photo 是姓名前面的头像。姓名后面的头像是共同好友的, 不能拿来用。
func (c *topCard) photo(main *html.Node) *html.Node {
	for n := range main.Descendants() {
		if n == c.name {
			break
		}
		if n.Type == html.ElementNode && n.Data == "img" && strings.Contains(attr(n, "src"), "/profile-displayphoto") {
			return n
		}
	}
	return nil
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
	main := find(root, func(n *html.Node) bool { return n.Data == "main" || attr(n, "role") == "main" })
	if main == nil {
		return nil
	}
	p := &Profile{}
	var sections strings.Builder
	seen := make(map[string]bool)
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
		if kind == nil || seen[kind.key] || textOf(section) == label {
			continue
		}
		if label == "" {
			label = kind.title
		}
		seen[kind.key] = true
		p.Sections = append(p.Sections, kind.key)
		fmt.Fprintf(&sections, "<section><h2>%s</h2>", html.EscapeString(label))
		writeSection(&sections, section, heading, base)
		sections.WriteString("</section>\n")
	}

	p.Name = textOf(find(main, func(n *html.Node) bool {
		return n.Data == "h1" && (hasClass(n, "top-card-layout__title") || hasClass(n, "text-heading-xlarge")) ||
			n.Data == "p" && attr(n.Parent, "data-view-name") == "profile-top-card-verified-badge"
	}))
	if p.Name == "" && sections.Len() > 0 {
		p.Name = textOf(find(main, func(n *html.Node) bool { return isHeading(n, "1") }))
	}
	var card *topCard
	if p.Name == "" {
		if card = findTopCard(main, base, canonical); card != nil {
			p.Name = textOf(card.name)
		}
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
	if card != nil {
		p.Headline, p.Location = card.details(main)
	}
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
	if photo == nil && card != nil {
		photo = card.photo(main)
	}
	var images []string
	if photo != nil {
		images = append(images, attr(photo, "src"), attr(photo, "data-delayed-url"))
	}
	images = append(images, stringField(person["image"]))
	if image, ok := person["image"].(map[string]any); ok {
		images = append(images, stringField(image["url"]))
	}
	for _, raw := range images {
		if u := safeURL(base, raw); u != nil && (u.Hostname() == "licdn.com" || strings.HasSuffix(u.Hostname(), ".licdn.com")) {
			p.Image = u.String()
			break
		}
	}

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
	out.WriteString(sections.String())
	if about := stringField(person["description"]); about != "" && !seen["about"] {
		title := "About"
		if doc := find(root, func(n *html.Node) bool { return n.Data == "html" }); strings.HasPrefix(attr(doc, "lang"), "zh") {
			title = "关于"
		}
		fmt.Fprintf(&out, "<section><h2>%s</h2><p>%s</p></section>\n", title, html.EscapeString(about))
	}
	out.WriteString("</article>")
	p.HTML = out.String()
	return p
}
