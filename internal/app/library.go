package app

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/unijogger/keep-downloader/internal/lang"
)

// 「已保存」列出存储位置里保存过的内容。每个条目保存时旁边都写了一个同名 .json,
// 这里读这些 .json, 不另建数据库: 用户在文件夹里删掉或移走的文件, 下次读取时自然不再列出。

// savedItem 是「已保存」里的一项。
type savedItem struct {
	ID       string  `json:"id"`   // .json 的文件名, 打开与显示位置时用它找回文件
	File     string  `json:"file"` // 保存的文件名, 与 .json 在同一个文件夹里
	Kind     string  `json:"kind"` // article、video、audio、image、gallery、document, 认不出时为空
	Title    string  `json:"title"`
	Author   string  `json:"author,omitempty"`
	Source   string  `json:"source,omitempty"`
	URL      string  `json:"url,omitempty"`
	Duration float64 `json:"duration,omitempty"`
	Saved    int64   `json:"saved"` // 保存时间, Unix 毫秒
	Size     int64   `json:"size"`  // 文件大小; 文章只算 .html 本身
}

type libraryView struct {
	Dir   string      `json:"dir"`
	Items []savedItem `json:"items"`
}

// library 记着读过的 .json, 文件没变就不再解析: 评论多的 .json 有几百 KB。
type library struct {
	mu    sync.Mutex
	cache map[string]sidecar // .json 的完整路径 → 上次读到的内容
}

type sidecar struct {
	mod  time.Time
	size int64
	item savedItem
	ok   bool // 是本程序写的、读得懂的记录
}

func newLibrary() *library { return &library{cache: map[string]sidecar{}} }

// maxSidecarBytes 以上的 .json 不读: 本程序写的记录到不了这么大。
const maxSidecarBytes = 16 << 20

// list 列出 dir 里保存过的内容, 新保存的在前。文件夹还不存在时返回空列表。
func (l *library) list(dir string) ([]savedItem, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return []savedItem{}, nil
	}
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	seen := map[string]bool{}
	items := []savedItem{}
	for _, de := range ents {
		name := de.Name()
		if de.IsDir() || !strings.EqualFold(filepath.Ext(name), ".json") {
			continue
		}
		info, err := de.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		p := filepath.Join(dir, name)
		seen[p] = true
		c, hit := l.cache[p]
		if !hit || !c.mod.Equal(info.ModTime()) || c.size != info.Size() {
			c = sidecar{mod: info.ModTime(), size: info.Size()}
			c.item, c.ok = readSidecar(p, info.Size())
			l.cache[p] = c
		}
		if !c.ok {
			continue
		}
		fi, err := os.Stat(filepath.Join(dir, c.item.File))
		if err != nil || !fi.Mode().IsRegular() {
			continue // 文件被移走或删除了, 只剩下 .json
		}
		it := c.item
		it.Size = fi.Size()
		items = append(items, it)
	}
	for p := range l.cache {
		if !seen[p] {
			delete(l.cache, p)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Saved > items[j].Saved })
	return items, nil
}

// readSidecar 读一个 .json; 不是本程序写的记录 (缺少文件名或保存时间) 时返回 false。
func readSidecar(p string, size int64) (savedItem, bool) {
	if size > maxSidecarBytes {
		return savedItem{}, false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return savedItem{}, false
	}
	var md struct {
		Title    string  `json:"title"`
		Author   string  `json:"author"`
		Source   string  `json:"source"`
		URL      string  `json:"url"`
		Saved    string  `json:"saved"`
		Duration float64 `json:"duration"`
		Kind     string  `json:"kind"`
		File     string  `json:"file"`
	}
	if json.Unmarshal(b, &md) != nil || !plainName(md.File) {
		return savedItem{}, false
	}
	saved, err := time.Parse(time.RFC3339, md.Saved)
	if err != nil {
		return savedItem{}, false
	}
	kind := md.Kind
	if kind == "" {
		kind = kindByExt(md.File)
	}
	title := strings.TrimSpace(md.Title)
	if title == "" {
		title = strings.TrimSuffix(md.File, filepath.Ext(md.File))
	}
	return savedItem{
		ID: filepath.Base(p), File: md.File, Kind: kind, Title: title, Author: md.Author,
		Source: md.Source, URL: md.URL, Duration: md.Duration, Saved: saved.UnixMilli(),
	}, true
}

// plainName 判断 name 是不是单纯的文件名, 不含路径。
func plainName(name string) bool {
	return name != "" && name != "." && name != ".." && filepath.Base(name) == name && !strings.ContainsAny(name, `/\`)
}

// kindByExt 按扩展名判断类型, 给记录里没写类型的 .json (较早的版本保存的) 用。
func kindByExt(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".html", ".htm":
		return "article"
	case ".mp3", ".m4a", ".aac", ".flac", ".wav", ".ogg", ".opus", ".wma":
		return "audio"
	case ".mp4", ".mkv", ".webm", ".mov", ".m4v", ".flv", ".avi", ".ts":
		return "video"
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".avif":
		return "image"
	case ".pdf", ".doc", ".docx", ".ppt", ".pptx", ".xls", ".xlsx", ".epub", ".txt", ".md":
		return "document"
	}
	return ""
}

// savedPath 按「已保存」里一项的 id 找到它记录的文件。只认当前存储位置里的记录与文件。
func (a *App) savedPath(id string) (string, error) {
	dir := a.cfg.get().SaveDir
	if !plainName(id) || !strings.EqualFold(filepath.Ext(id), ".json") {
		return "", errors.New(lang.T("没有这一项", "No such item"))
	}
	p := filepath.Join(dir, id)
	info, err := os.Stat(p)
	if err != nil {
		return "", errors.New(lang.T("下载位置里已经没有这一项的记录了", "The download location no longer has a record of this item"))
	}
	it, ok := readSidecar(p, info.Size())
	if !ok {
		return "", errors.New(lang.T("这一项的记录读不出来", "The record of this item can't be read"))
	}
	f := filepath.Join(dir, it.File)
	if fi, err := os.Stat(f); err != nil || !fi.Mode().IsRegular() {
		return "", errFileMoved()
	}
	return f, nil
}
