package app

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/unijogger/keep-downloader/internal/fetch"
	"github.com/unijogger/keep-downloader/internal/lang"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

// saveEntry 把一个条目存进 dir, 返回保存的文件路径。文章存为 .html, 图片放在同名的
// 「名称_files」文件夹里; 其它条目存为媒体文件。每个条目旁边另存一个同名 .json 记录元数据。
func (a *App) saveEntry(ctx context.Context, m sdk.MediaInfo, dir string, progress func(string)) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	cfg := a.cfg.get()
	base := fileBase(m, cfg.FilenameLen, cfg.FilenameTime)
	var (
		saved string
		err   error
	)
	if content, ok := a.store.getContent(m.Id); ok && (m.Classify == "article" || m.Suffix == ".html") {
		saved, err = a.saveArticle(ctx, m, content, dir, base, progress)
	} else {
		saved, err = a.saveMedia(ctx, m, dir, base, progress)
	}
	if err != nil {
		return "", err
	}
	var transcodeErr error
	if cfg.TranscodeHEVC && contentKind(m) == "video" {
		if _, err := fetch.TranscodeToH264(ctx, saved, progress); errors.Is(err, fetch.ErrCancelled) {
			return "", err
		} else if err != nil {
			log.Printf("transcode %s: %v", saved, err)
			transcodeErr = err
		}
	}
	if err := a.writeMetadata(saved, m); err != nil {
		return saved, fmt.Errorf(lang.T("已下载, 但元数据写入失败: %w", "Downloaded, but the metadata couldn't be written: %w"), err)
	}
	if transcodeErr != nil {
		return saved, fmt.Errorf(lang.T("已下载, 但%w", "Downloaded, but %w"), transcodeErr)
	}
	return saved, nil
}

func (a *App) saveMedia(ctx context.Context, m sdk.MediaInfo, dir, base string, progress func(string)) (string, error) {
	suffix := m.Suffix
	if suffix == "" {
		suffix = ".mp4"
	}
	// 适配器自己会下载的 (要解密、要合并分轨), 交回给它。
	if f, ok := a.adapterByName(m.OtherData[sdk.OtherKeyAdapter]).(sdk.Fetcher); ok {
		p, handled, err := f.Fetch(ctx, m, dir, base+suffix, progress)
		if handled {
			if err != nil {
				return "", err
			}
			if !insideDir(p, dir) {
				return "", fmt.Errorf(lang.T("适配器返回的文件不在下载位置里: %s", "The plugin returned a file outside the download location: %s"), p)
			}
			return p, nil
		}
	}
	if m.Url == "" {
		return "", errors.New(lang.T("条目没有下载地址", "This item has no download address"))
	}
	p, err := fetch.Download(ctx, m.Url, filepath.Join(dir, base+suffix), fetch.Options{
		Headers: fetch.HeadersFromOtherData(m.OtherData[sdk.OtherKeyHeaders]),
		Proxy:   fetch.ProxyFor(m.Url),
		Progress: func(done, total int64) {
			if total > 0 {
				progress(fmt.Sprintf("%d%%", done*100/total))
			} else {
				progress(fmt.Sprintf("%.1f MB", float64(done)/1e6))
			}
		},
	})
	if err != nil {
		return "", err
	}
	if err := fetch.CheckMediaFile(p, m.Classify); err != nil {
		return "", err
	}
	return p, nil
}

var (
	scriptRe = regexp.MustCompile(`(?is)<script\b[^>]*>.*?</script>`)
	imgTagRe = regexp.MustCompile(`(?is)<img\b[^>]*>`)
	imgSrcRe = regexp.MustCompile(`(?is)\s(data-src|src)\s*=\s*("[^"]*"|'[^']*')`)
)

// saveArticle 存文章: 去掉脚本 (打开存下的页面时不再访问网络), 把图片下载到同名文件夹,
// 并把图片地址改成相对路径。下载失败的图片保留原地址。
func (a *App) saveArticle(ctx context.Context, m sdk.MediaInfo, content []byte, dir, base string, progress func(string)) (string, error) {
	htmlPath := uniquePath(filepath.Join(dir, base+".html"))
	filesName := strings.TrimSuffix(filepath.Base(htmlPath), ".html") + "_files"
	page := scriptRe.ReplaceAllString(string(content), "")

	// 收集每个 <img> 的图片地址: 优先 data-src (懒加载的真实地址), 其次 src。
	tags := imgTagRe.FindAllString(page, -1)
	var urls []string
	seen := map[string]bool{}
	for _, tag := range tags {
		if u := imageURL(tag); u != "" && !seen[u] {
			seen[u] = true
			urls = append(urls, u)
		}
	}

	local := map[string]string{} // 图片地址 → 相对路径
	if len(urls) > 0 {
		if err := os.MkdirAll(filepath.Join(dir, filesName), 0o755); err != nil {
			return "", err
		}
		client := a.downloadClient()
		referer := pageOrigin(m)
		ua := userAgent
		if s := strings.TrimSpace(a.cfg.get().UserAgent); s != "" {
			ua = s
		}
		var mu sync.Mutex
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		done := 0
		for _, u := range urls {
			wg.Add(1)
			sem <- struct{}{}
			go func(u string) {
				defer func() { <-sem; wg.Done() }()
				name, err := downloadImage(ctx, client, u, referer, ua, filepath.Join(dir, filesName))
				mu.Lock()
				defer mu.Unlock()
				done++
				progress(fmt.Sprintf(lang.T("图片 %d/%d", "Images %d/%d"), done, len(urls)))
				if err == nil {
					local[u] = filesName + "/" + name
				}
			}(u)
		}
		wg.Wait()
		if ctx.Err() != nil {
			_ = os.RemoveAll(filepath.Join(dir, filesName))
			return "", fetch.ErrCancelled
		}
	}

	page = imgTagRe.ReplaceAllStringFunc(page, func(tag string) string {
		rel, ok := local[imageURL(tag)]
		if !ok {
			return tag
		}
		attr := ` src="` + html.EscapeString(rel) + `"`
		out := imgSrcRe.ReplaceAllString(tag, "")
		return strings.Replace(out, "<img", "<img"+attr, 1)
	})
	if err := os.WriteFile(htmlPath, []byte(page), 0o644); err != nil {
		return "", err
	}
	return htmlPath, nil
}

// imageURL 取 <img> 标签的图片地址, 只认 http(s) 与 // 开头的地址。
func imageURL(tag string) string {
	var src, dataSrc string
	for _, m := range imgSrcRe.FindAllStringSubmatch(tag, -1) {
		v := html.UnescapeString(strings.Trim(m[2], `"'`))
		if strings.EqualFold(m[1], "data-src") {
			dataSrc = v
		} else {
			src = v
		}
	}
	u := dataSrc
	if u == "" {
		u = src
	}
	if strings.HasPrefix(u, "//") {
		u = "https:" + u
	}
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return ""
	}
	return u
}

// pageOrigin 取文章页的源 (scheme://host/) 作图片的 Referer: 浏览器在原页面里加载这些图时
// 带的就是它, 图片站的防盗链校验的也是它。
func pageOrigin(m sdk.MediaInfo) string {
	for _, raw := range []string{m.CanonicalURL, m.Url} {
		if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
			return u.Scheme + "://" + u.Host + "/"
		}
	}
	return ""
}

const maxImageBytes = 50 << 20

func downloadImage(ctx context.Context, client *http.Client, u, referer, ua, dir string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	req.Header.Set("User-Agent", ua)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("状态码 %d", resp.StatusCode)
	}
	ct, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if !strings.HasPrefix(ct, "image/") {
		return "", fmt.Errorf("不是图片: %s", ct)
	}
	sum := md5.Sum([]byte(u))
	name := hex.EncodeToString(sum[:8]) + imageExt(ct, u)
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxImageBytes {
		return "", errors.New("图片过大")
	}
	return name, os.WriteFile(filepath.Join(dir, name), data, 0o644)
}

func imageExt(contentType, u string) string {
	switch contentType {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/svg+xml":
		return ".svg"
	case "image/avif":
		return ".avif"
	}
	if pu, err := url.Parse(u); err == nil {
		if ext := strings.ToLower(path.Ext(pu.Path)); len(ext) > 1 && len(ext) <= 5 {
			return ext
		}
	}
	return ".img"
}

// contentKind 是条目的类型, 与界面上的类型筛选同一套: 文章、视频、音频、图片、图集、文档。
// 视频号的图集由适配器报成 article, 这里单列为图集; 没报类型的按扩展名认。
func contentKind(m sdk.MediaInfo) string {
	if m.OtherData["media_kind"] == "gallery" {
		return "gallery"
	}
	if m.Classify == "" {
		return kindByExt(m.Suffix)
	}
	return m.Classify
}

// metadata 是保存在条目旁边的 .json。
type metadata struct {
	Title       string                   `json:"title"`
	Kind        string                   `json:"kind,omitempty"` // article、video、audio、image、gallery、document, 见 contentKind
	Description string                   `json:"description,omitempty"`
	Author      string                   `json:"author,omitempty"`
	AuthorID    string                   `json:"author_id,omitempty"`
	Source      string                   `json:"source,omitempty"`
	URL         string                   `json:"url,omitempty"`
	Published   string                   `json:"published,omitempty"`
	Saved       string                   `json:"saved"`
	Duration    float64                  `json:"duration,omitempty"`
	Topics      []string                 `json:"topics,omitempty"`
	Counts      map[string]int           `json:"counts,omitempty"`
	Comments    []map[string]interface{} `json:"comments,omitempty"`
	Extra       map[string]any           `json:"extra,omitempty"`
	File        string                   `json:"file"`
}

// metadataExtra 取出 OtherData 中描述条目的键 (sdk.MetadataKeys); 请求头等下载参数不写进文件。
func metadataExtra(other map[string]string) map[string]any {
	extra := map[string]any{}
	for _, k := range sdk.MetadataKeys {
		v := other[k]
		if v == "" {
			continue
		}
		switch k {
		case "chapters":
			var chapters []map[string]any
			if json.Unmarshal([]byte(v), &chapters) == nil {
				extra[k] = chapters
			}
		case "mentioned":
			extra[k] = strings.Split(v, "#")
		default:
			extra[k] = v
		}
	}
	if len(extra) == 0 {
		return nil
	}
	return extra
}

func metadataPath(saved string) string {
	return strings.TrimSuffix(saved, filepath.Ext(saved)) + ".json"
}

// writeMetadata 写条目旁边的 .json; 评论区数据到得晚时会再写一次。
func (a *App) writeMetadata(saved string, m sdk.MediaInfo) error {
	md := metadata{
		Title:       entryTitle(m),
		Kind:        contentKind(m),
		Description: m.Description,
		Author:      m.Author,
		AuthorID:    m.AuthorHandle,
		Source:      firstNonEmpty(m.SourcePlatform, m.Domain),
		URL:         firstNonEmpty(m.CanonicalURL, m.Url),
		Saved:       time.Now().Format(time.RFC3339),
		Duration:    m.Duration,
		Topics:      m.Topics,
		File:        filepath.Base(saved),
	}
	if m.PublishTime > 0 {
		md.Published = time.Unix(m.PublishTime, 0).Format(time.RFC3339)
	}
	counts := map[string]int{}
	for k, v := range map[string]int{"comments": m.CommentCount, "likes": m.LikeCount, "shares": m.ShareCount, "favorites": m.FavCount} {
		if v > 0 {
			counts[k] = v
		}
	}
	if m.ExternalID != "" {
		if c, ok := a.store.commentsFor(m.ExternalID); ok {
			for k, v := range map[string]*int{"comments": c.CommentCount, "likes": c.LikeCount, "shares": c.ShareCount, "favorites": c.FavCount, "reads": c.ReadCount} {
				if v != nil {
					counts[k] = *v
				}
			}
			md.Comments = c.Comments
		}
	}
	if len(counts) > 0 {
		md.Counts = counts
	}
	md.Extra = metadataExtra(m.OtherData)
	b, err := json.MarshalIndent(md, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(metadataPath(saved), b, 0o644)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// entryTitle 是条目的标题: 平台给的标题, 否则取说明文字的第一行, 再没有时取地址里的文件名
// (资源捕获列出的条目多半只有地址)。界面上的标题按同样的先后取。
func entryTitle(m sdk.MediaInfo) string {
	if t := strings.TrimSpace(m.Title); t != "" {
		return t
	}
	line, _, _ := strings.Cut(strings.TrimSpace(m.Description), "\n")
	if line = strings.TrimSpace(line); line != "" {
		return line
	}
	return urlFileName(firstNonEmpty(m.Url, m.CanonicalURL))
}

// urlFileName 是地址路径的最后一段, 已解码; 没有时为空。
func urlFileName(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	name := path.Base(u.Path)
	if name == "/" || name == "." {
		return ""
	}
	return strings.TrimSpace(name)
}

var unsafeName = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]+`)

// maxBaseBytes 是文件名 (不含扩展名) 最多占的字节数。多数文件系统的文件名上限是 255 字节,
// 要给扩展名、重名时加的 (1)、文章旁的 _files 留出位置; 80 个汉字正好 240 字节。
const maxBaseBytes = 240

// fileBase 由标题生成文件名 (不含扩展名): 去掉文件系统不允许的字符, 最长 maxLen 个字
// (设置里的文件名长度, 默认 80); withTime 时在后面加 _YYYYMMDDhhmmss。加上时间后仍不超过
// maxBaseBytes 字节, 超出时截短标题。
func fileBase(m sdk.MediaInfo, maxLen int, withTime bool) string {
	if maxLen <= 0 {
		maxLen = defaultFilenameLen
	}
	title := entryTitle(m)
	// 取自地址的文件名常带着与条目相同的扩展名, 去掉它, 免得存成 photo.jpg.jpg。
	if ext := path.Ext(title); ext != "" && strings.EqualFold(ext, m.Suffix) {
		title = strings.TrimSuffix(title, ext)
	}
	name := unsafeName.ReplaceAllString(title, " ")
	name = strings.Join(strings.Fields(name), " ")
	name = strings.Trim(name, ". ")
	if utf8.RuneCountInString(name) > maxLen {
		name = string([]rune(name)[:maxLen])
		name = strings.TrimRight(name, ". ")
	}
	if name == "" {
		name = m.Id
	}
	if name == "" {
		name = "untitled"
	}
	stamp := ""
	if withTime {
		stamp = "_" + time.Now().Format("20060102150405")
	}
	if len(name)+len(stamp) > maxBaseBytes {
		r := []rune(name)
		for len(r) > 1 && len(string(r))+len(stamp) > maxBaseBytes {
			r = r[:len(r)-1]
		}
		name = strings.TrimRight(string(r), ". ")
	}
	return name + stamp
}

// progressKind 把进度文字里的数字去掉, 得到它是哪一类进度: 「45%」与「46%」同类,
// 「转码中」与「100%」不同类。保存时按它决定哪些进度可以跳过不显示。
func progressKind(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r == '.' {
			return -1
		}
		return r
	}, s)
}

// uniquePath 在 p 已存在时返回「名称(1).扩展名」「名称(2).扩展名」…中第一个不存在的。
func uniquePath(p string) string {
	if _, err := os.Stat(p); err != nil {
		return p
	}
	ext := filepath.Ext(p)
	stem := strings.TrimSuffix(p, ext)
	for i := 1; ; i++ {
		c := fmt.Sprintf("%s(%d)%s", stem, i, ext)
		if _, err := os.Stat(c); err != nil {
			return c
		}
	}
}

func insideDir(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
