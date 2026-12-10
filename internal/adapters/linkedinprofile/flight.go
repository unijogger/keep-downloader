package linkedinprofile

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// LinkedIn 登录后的网页由服务端生成界面: 站内打开主页、滚动到某个栏目时, 接口返回的不是数据,
// 而是 React 的流式格式 (Flight), 里面是已经排好的界面。ParseFlight 把它还原成 HTML 节点,
// 之后与网页走同一套提取。
//
// 每行是「编号:内容」。内容是 JSON, 或者以大写字母开头: I 是组件的代码, T 是长文字 (后面写着字节数,
// 文字里可以有换行), 其余的用不到。JSON 里 ["$", 标签, 键, 属性] 是一个元素; "$L1a" 或 "$1a" 引用
// 编号为 1a 的一行, "$1a:props:children" 引用其中的一部分; 以 $ 开头的普通文字写成 "$$"。

const (
	flightMaxSteps = 500_000 // 引用可以成环, 靠这两个上限停下
	flightMaxDepth = 400
)

var (
	flightRef = regexp.MustCompile(`^\$L?([0-9a-f]+)((?::[^:]+)*)$`)
	htmlTag   = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
)

type flight struct {
	rows  map[string]any
	steps int
}

// ParseFlight 还原一个流式响应; 读不懂的行跳过, 一行都读不懂时返回没有内容的节点。
func ParseFlight(data []byte) *html.Node {
	f := &flight{rows: map[string]any{}}
	for len(data) > 0 {
		id, rest, ok := bytes.Cut(data, []byte(":"))
		if !ok {
			break
		}
		if len(rest) > 0 && rest[0] == 'T' {
			size, text, ok := bytes.Cut(rest[1:], []byte(","))
			n, err := strconv.ParseInt(string(size), 16, 32)
			if ok && err == nil && n >= 0 && int(n) <= len(text) {
				f.rows[string(id)] = flightText(text[:n])
				data = text[n:]
				continue
			}
		}
		line, next, _ := bytes.Cut(rest, []byte("\n"))
		data = next
		var v any
		if json.Unmarshal(line, &v) == nil {
			f.rows[string(id)] = v
		}
	}
	root := &html.Node{Type: html.ElementNode, Data: "div"}
	f.add(root, f.rows["0"], 0)
	return root
}

// flightText 是长文字, 里面的 $ 没有特殊含义。
type flightText string

func (f *flight) add(parent *html.Node, v any, depth int) {
	f.steps++
	if depth > flightMaxDepth || f.steps > flightMaxSteps {
		return
	}
	switch v := v.(type) {
	case flightText:
		addText(parent, string(v))
	case string:
		switch {
		case strings.HasPrefix(v, "$$"):
			addText(parent, v[1:])
		case strings.HasPrefix(v, "$"):
			f.add(parent, f.resolve(v), depth+1)
		default:
			addText(parent, v)
		}
	case float64:
		addText(parent, strconv.FormatFloat(v, 'f', -1, 64))
	case []any:
		if len(v) >= 4 && v[0] == "$" {
			f.element(parent, v, depth)
			return
		}
		for _, child := range v {
			f.add(parent, child, depth+1)
		}
	case map[string]any: // 站内打开主页时, 最外面是各层布局的列表
		f.add(parent, v["component"], depth+1)
	}
}

func addText(parent *html.Node, s string) {
	parent.AppendChild(&html.Node{Type: html.TextNode, Data: s})
}

// resolve 取出引用指向的内容; 不是引用的 ("$undefined"、"$Sreact.fragment" 等) 返回 nil。
func (f *flight) resolve(ref string) any {
	m := flightRef.FindStringSubmatch(ref)
	if m == nil {
		return nil
	}
	v := f.rows[m[1]]
	for _, key := range strings.Split(m[2], ":")[1:] {
		switch x := v.(type) {
		case map[string]any:
			v = x[key]
		case []any:
			i := slices.Index([]string{"$", "type", "key", "props"}, key)
			if i < 0 || len(x) < 4 || x[0] != "$" {
				n, err := strconv.Atoi(key)
				if err != nil {
					return nil
				}
				i = n
			}
			if i < 0 || i >= len(x) {
				return nil
			}
			v = x[i]
		default:
			return nil
		}
	}
	return v
}

func (f *flight) element(parent *html.Node, v []any, depth int) {
	props, _ := v[3].(map[string]any)
	if s, ok := v[3].(string); ok {
		props, _ = f.resolve(s).(map[string]any)
	}
	tag, _ := v[1].(string)
	if htmlTag.MatchString(tag) {
		f.add(addElement(parent, tag, props), props["children"], depth+1)
		return
	}
	// LinkedIn 自己的组件: 按钮不要; 文字与图片的内容写在各自的属性里; 其余的只是包在外面。
	if props["buttonProps"] != nil {
		return
	}
	if text, ok := props["textProps"].(map[string]any); ok {
		tag, _ := text["tagName"].(string)
		if !htmlTag.MatchString(tag) {
			tag = "p"
		}
		f.add(addElement(parent, tag, text), text["children"], depth+1)
		return
	}
	if src := renditionURL(props["renderPayload"]); src != "" {
		alt, _ := props["a11yText"].(string)
		addElement(parent, "img", map[string]any{"src": src, "alt": alt})
		return
	}
	if key, _ := props["componentkey"].(string); key != "" {
		parent = addElement(parent, "div", map[string]any{"componentkey": key})
	}
	// anchor 是带弹出层的内容, 认证过的用户姓名在这里面。
	for _, key := range []string{"anchor", "children", "initialContent", "rendererWorkspace"} {
		f.add(parent, props[key], depth+1)
	}
}

func addElement(parent *html.Node, tag string, props map[string]any) *html.Node {
	n := &html.Node{Type: html.ElementNode, Data: tag}
	for _, key := range []string{"id", "componentkey", "href", "src", "alt", "role", "aria-level", "aria-hidden", "datetime"} {
		switch value := props[key].(type) {
		case string:
			if !strings.HasPrefix(value, "$") {
				n.Attr = append(n.Attr, html.Attribute{Key: key, Val: value})
			}
		case bool, float64:
			b, _ := json.Marshal(value)
			n.Attr = append(n.Attr, html.Attribute{Key: key, Val: string(b)})
		}
	}
	parent.AppendChild(n)
	return n
}

// renditionURL 从图片的几种尺寸里选 400 像素的, 没有时选最接近的。
func renditionURL(payload any) string {
	p, _ := payload.(map[string]any)
	root, _ := p["rootUrl"].(string)
	renditions, _ := p["imageRenditions"].([]any)
	best, distance := "", 0.0
	for _, r := range renditions {
		r, _ := r.(map[string]any)
		width, _ := r["width"].(float64)
		suffix, _ := r["suffixUrl"].(string)
		d := max(width-400, 400-width)
		if suffix != "" && (best == "" || d < distance) {
			best, distance = suffix, d
		}
	}
	if root == "" || best == "" {
		return ""
	}
	return root + best
}
