package adapters

import (
	"cmp"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/elazarl/goproxy"

	"github.com/unijogger/keep-downloader/internal/lang"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

// XPlugin reads the GraphQL responses produced when the browser opens a post.
type XPlugin struct {
	bridge *sdk.Bridge
	mu     sync.Mutex // Serialize reporting and replacement of the same saved body.
}

func init() { Register(&XPlugin{}) }

var (
	xOperation = regexp.MustCompile(`^/(?:i/api/)?graphql/[^/]+/(TweetDetail|TweetResultByRestId)$`)
	xStatus    = regexp.MustCompile(`^/(?:i/web|[A-Za-z0-9_]+)/status/([0-9]+)(?:/|$)`)
	xID        = regexp.MustCompile(`^[0-9]+$`)
	xHandle    = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

	xInfo = sdk.Info{
		Name:     "x",
		Title:    sdk.Text{ZH: "X", EN: "X"},
		Desc:     sdk.Text{ZH: "打开过的帖子、配图与视频封面和链接", EN: "Posts you open, with their images, video covers and links"},
		Platform: "x",
		Sites:    []string{"x.com", "twitter.com"},
		Pages:    []sdk.Page{{Host: "x.com", Path: xStatus}, {Host: "twitter.com", Path: xStatus}},
		Examples: []string{
			`https://x.com/i/api/graphql/example/TweetDetail?variables=%7B%22focalTweetId%22%3A%221%22%7D`,
			`https://twitter.com/i/api/graphql/example/TweetResultByRestId?variables=%7B%22tweetId%22%3A%221%22%7D`,
		},
	}
)

func (*XPlugin) Info() sdk.Info            { return xInfo }
func (p *XPlugin) SetBridge(b *sdk.Bridge) { p.bridge = b }

func (*XPlugin) Matches(host, requestPath string) bool {
	return sdk.OnSite(host, xInfo.Sites...) && xOperation.MatchString(requestPath)
}

func (*XPlugin) OnRequest(r *http.Request, _ *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	if id, _ := xRequestPost(r); id != "" {
		sdk.AcceptGzip(r)
	}
	return nil, nil
}

func (p *XPlugin) OnResponse(resp *http.Response, _ *goproxy.ProxyCtx) *http.Response {
	if resp == nil || resp.Request == nil || resp.Body == nil || resp.StatusCode != http.StatusOK {
		return nil
	}
	id, detail := xRequestPost(resp.Request)
	if id == "" {
		return nil
	}
	body, err := sdk.ReadBody(resp, maxBody)
	if err != nil {
		p.bridge.Log(fmt.Sprintf("[x] read post response: %v", err))
		return nil
	}
	safeGo(func() {
		posts := parseXPosts(body)
		if focus := posts[id]; focus != nil && (focus.text != "" || len(focus.media) != 0 || focus.quoteID != "") {
			p.report(focus, posts, detail)
		}
	})
	return nil
}

func xRequestPost(r *http.Request) (id string, detail bool) {
	var variables struct {
		FocalTweetID string `json:"focalTweetId"`
		TweetID      string `json:"tweetId"`
	}
	if r.Method != http.MethodGet || json.Unmarshal([]byte(r.URL.Query().Get("variables")), &variables) != nil {
		return "", false
	}
	switch path.Base(r.URL.Path) {
	case "TweetDetail":
		if xID.MatchString(variables.FocalTweetID) {
			return variables.FocalTweetID, true
		}
	case "TweetResultByRestId":
		// This operation also runs for previews. Only use it for the open post.
		referrer, err := url.Parse(r.Referer())
		if err == nil && sdk.OnSite(referrer.Host, xInfo.Sites...) {
			if match := xStatus.FindStringSubmatch(referrer.Path); match != nil && match[1] == variables.TweetID {
				return variables.TweetID, false
			}
		}
	}
	return "", false
}

type xPost struct {
	id, replyID, quoteID     string
	authorID, handle, author string
	avatar, text             string
	published                time.Time
	media                    []xMedia
}

type xMedia struct {
	kind, image, alt, video string
}

func parseXPosts(body []byte) map[string]*xPost {
	var envelope struct{ Data map[string]any }
	if json.Unmarshal(body, &envelope) != nil {
		return nil
	}
	posts := make(map[string]*xPost)
	// Detail responses contain both Timelineitems and modules, with quotes nested in individual posts.
	var visit func(any, int)
	visit = func(v any, depth int) {
		if depth > 32 {
			return
		}
		switch v := v.(type) {
		case map[string]any:
			kind := jStr(v, "__typename")
			if kind == "TweetTombstone" || kind == "TweetUnavailable" {
				return
			}
			legacy := jMap(v, "legacy")
			id := cmp.Or(jStr(v, "rest_id"), jStr(legacy, "id_str"))
			if xID.MatchString(id) && (kind == "Tweet" || kind == "" && jStr(legacy, "full_text") != "") {
				post := parseXPost(v, legacy, id)
				if previous := posts[id]; previous == nil || len(post.text) > len(previous.text) || len(post.media) > len(previous.media) {
					posts[id] = post
				}
			}
			for _, child := range v {
				visit(child, depth+1)
			}
		case []any:
			for _, child := range v {
				visit(child, depth+1)
			}
		}
	}
	visit(envelope.Data, 0)
	return posts
}

func parseXPost(node, legacy map[string]any, id string) *xPost {
	user := jMap(jMap(jMap(node, "core"), "user_results"), "result")
	core, oldUser := jMap(user, "core"), jMap(user, "legacy")
	published, _ := time.Parse(time.RubyDate, jStr(legacy, "created_at"))
	quote := jMap(jMap(node, "quoted_status_result"), "result")
	if jStr(quote, "__typename") == "TweetWithVisibilityResults" {
		quote = jMap(quote, "tweet")
	}
	quoteID := cmp.Or(jStr(legacy, "quoted_status_id_str"), jStr(quote, "rest_id"))
	if !xID.MatchString(quoteID) {
		quoteID = ""
	}
	post := &xPost{
		id: id, replyID: jStr(legacy, "in_reply_to_status_id_str"), quoteID: quoteID,
		authorID:  cmp.Or(jStr(user, "rest_id"), jStr(legacy, "user_id_str")),
		handle:    cmp.Or(jStr(core, "screen_name"), jStr(oldUser, "screen_name")),
		author:    cmp.Or(jStr(core, "name"), jStr(oldUser, "name")),
		avatar:    cmp.Or(jStr(jMap(user, "avatar"), "image_url"), jStr(oldUser, "profile_image_url_https")),
		published: published,
	}
	entities := jMap(legacy, "entities")
	text := jStr(legacy, "full_text")
	note := jMap(jMap(jMap(node, "note_tweet"), "note_tweet_results"), "result")
	if full := jStr(note, "text"); full != "" {
		text = full
		if noteEntities := jMap(note, "entity_set"); noteEntities != nil {
			entities = noteEntities
		}
	}
	for _, entity := range jSlice(entities, "urls") {
		link, _ := entity.(map[string]any)
		if short := jStr(link, "url"); short != "" {
			text = strings.ReplaceAll(text, short, cmp.Or(jStr(link, "expanded_url"), jStr(link, "display_url"), short))
		}
	}
	media := jSlice(jMap(legacy, "extended_entities"), "media")
	if len(media) == 0 {
		media = jSlice(jMap(legacy, "entities"), "media")
	}
	for _, item := range media {
		m, _ := item.(map[string]any)
		kind := jStr(m, "type")
		image := xMediaURL(jStr(m, "media_url_https"), "pbs.twimg.com")
		if !(kind == "photo" && image != "" || kind == "video" || kind == "animated_gif") {
			continue
		}
		if short := jStr(m, "url"); short != "" {
			text = strings.ReplaceAll(text, short, "")
		}
		var video string
		var best = -1
		for _, item := range jSlice(jMap(m, "video_info"), "variants") {
			variant, _ := item.(map[string]any)
			if bitrate := jInt(variant, "bitrate"); jStr(variant, "content_type") == "video/mp4" && bitrate > best {
				if link := xMediaURL(jStr(variant, "url"), "video.twimg.com"); link != "" {
					best, video = bitrate, link
				}
			}
		}
		post.media = append(post.media, xMedia{kind: kind, image: image, alt: jStr(m, "ext_alt_text"), video: video})
	}
	post.text = strings.TrimSpace(html.UnescapeString(text))
	return post
}

func xMediaURL(raw, host string) string {
	u, err := url.Parse(raw)
	if err == nil && u.Scheme == "https" && u.User == nil && sdk.OnSite(u.Host, host) {
		return u.String()
	}
	return ""
}

func (p *xPost) originalURL() string {
	if xHandle.MatchString(p.handle) {
		return "https://x.com/" + p.handle + "/status/" + p.id
	}
	return "https://x.com/i/status/" + p.id
}

func (p *xPost) sameAuthor(other *xPost) bool {
	if p.authorID != "" && other.authorID != "" {
		return p.authorID == other.authorID
	}
	return p.handle != "" && strings.EqualFold(p.handle, other.handle)
}

func xThread(focus *xPost, posts map[string]*xPost) ([]*xPost, *xPost) {
	seen := map[string]bool{focus.id: true}
	chain := []*xPost{focus}
	parent := posts[focus.replyID]
	for parent != nil && !seen[parent.id] && focus.sameAuthor(parent) {
		chain = append(chain, parent)
		seen[parent.id] = true
		parent = posts[parent.replyID]
	}
	if parent != nil && seen[parent.id] {
		parent = nil
	}
	slices.Reverse(chain)
	children := make(map[string][]*xPost)
	for _, post := range posts {
		if !seen[post.id] && focus.sameAuthor(post) {
			children[post.replyID] = append(children[post.replyID], post)
		}
	}
	var replies []*xPost
	for current := []*xPost{focus}; len(current) > 0; current = current[1:] {
		for _, reply := range children[current[0].id] {
			replies = append(replies, reply)
			current = append(current, reply)
		}
	}
	slices.SortFunc(replies, func(a, b *xPost) int {
		// Snowflake IDs are chronological, with newer IDs having at least as many digits.
		return cmp.Or(cmp.Compare(len(a.id), len(b.id)), strings.Compare(a.id, b.id))
	})
	return append(chain, replies...), parent
}

func writeXPost(b *strings.Builder, post *xPost) {
	author := cmp.Or(post.author, post.handle, "X")
	fmt.Fprintf(b, `<p><strong>%s</strong> · <a href="%s">%s</a></p>`, html.EscapeString(author), post.originalURL(), lang.T("原帖", "Original post"))
	if !post.published.IsZero() {
		fmt.Fprintf(b, `<p><time datetime="%s">%s</time></p>`, post.published.Format(time.RFC3339), post.published.Format("2006-01-02 15:04 MST"))
	}
	if post.text != "" {
		fmt.Fprintf(b, "<p>%s</p>", strings.ReplaceAll(html.EscapeString(post.text), "\n", "<br>\n"))
	}
	for _, media := range post.media {
		b.WriteString("<p>")
		if media.image != "" {
			fmt.Fprintf(b, `<img src="%s" alt="%s">`, html.EscapeString(media.image), html.EscapeString(media.alt))
		}
		if media.kind != "photo" {
			if media.video != "" {
				fmt.Fprintf(b, ` <a href="%s">%s</a>`, html.EscapeString(media.video), lang.T("打开视频", "Open video"))
			} else {
				fmt.Fprintf(b, ` <a href="%s">%s</a>`, post.originalURL(), lang.T("在 X 查看视频", "View video on X"))
			}
		}
		b.WriteString("</p>")
	}
}

func buildXHTML(focus *xPost, posts map[string]*xPost, title string) string {
	chain, parent := xThread(focus, posts)
	var b strings.Builder
	fmt.Fprintf(&b, `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title><style>body{max-width:44rem;margin:2rem auto;padding:0 1rem;font:1rem/1.6 system-ui;overflow-wrap:anywhere}img{max-width:100%%;height:auto}</style></head><body><article>`, html.EscapeString(title))
	if parent != nil {
		b.WriteString("<blockquote>")
		writeXPost(&b, parent)
		b.WriteString("</blockquote>")
	}
	for _, post := range chain {
		b.WriteString("<section>")
		writeXPost(&b, post)
		if quoted := posts[post.quoteID]; quoted != nil && quoted != post {
			b.WriteString("<blockquote>")
			writeXPost(&b, quoted)
			b.WriteString("</blockquote>")
		} else if post.quoteID != "" {
			fmt.Fprintf(&b, `<p><a href="https://x.com/i/status/%s">%s</a></p>`, post.quoteID, lang.T("查看引用帖", "View quoted post"))
		}
		b.WriteString("</section>")
	}
	b.WriteString("</article></body></html>")
	return b.String()
}

func (p *XPlugin) report(focus *xPost, posts map[string]*xPost, detail bool) {
	key := "x:post:" + focus.id
	original := focus.originalURL()
	firstLine, _, _ := strings.Cut(focus.text, "\n")
	title := cmp.Or(strings.TrimSpace(firstLine), lang.T("X 帖子", "X post"))
	if runes := []rune(title); len(runes) > 80 {
		title = string(runes[:80]) + "…"
	}
	entry := sdk.MediaInfo{
		Id: sdk.Md5(key), Url: original, CanonicalURL: original, ExternalID: focus.id,
		Classify: sdk.Article, Suffix: ".html", ContentType: "text/html", Played: true,
		Title: title, Description: focus.text, Author: focus.author, AuthorHandle: focus.handle, AuthorAvatar: focus.avatar,
	}
	if !focus.published.IsZero() {
		entry.PublishTime = focus.published.Unix()
	}
	for _, media := range focus.media {
		if media.image != "" {
			entry.CoverUrl = media.image
			break
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	first := claim(p.bridge, key)
	// A detail response can replace an earlier single-post response with its thread.
	if !first && !(detail && claim(p.bridge, key+":detail")) {
		return
	}
	if first && detail {
		claim(p.bridge, key+":detail")
	}
	p.bridge.SaveContent(entry.Id, []byte(buildXHTML(focus, posts, title)))
	if first {
		p.bridge.Report(entry)
	} else {
		p.bridge.UpdateMedia(entry)
	}
}
