package app

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/unijogger/keep-downloader/internal/lang"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

// 「已下载」列出下载过的内容。下载位置里只有用户要的文件, 列表另存在数据目录的 libraryFile 里:
// 只有这一个文件, 每项只记列表上要显示的几样, 文件被删掉的项随之去掉, 所以不会越积越多。

const libraryFile = "downloads.json"

// savedItem 是「已下载」里的一项。
type savedItem struct {
	ID       string  `json:"id"`   // 由 Path 算出, 界面用它指定打开哪一项
	Path     string  `json:"path"` // 保存的文件的完整路径
	File     string  `json:"file"` // 文件名, 不含路径
	Kind     string  `json:"kind"` // article、video、audio、image、gallery、document, 认不出时为空
	Title    string  `json:"title"`
	Author   string  `json:"author,omitempty"`
	Source   string  `json:"source,omitempty"`
	URL      string  `json:"url,omitempty"`
	Duration float64 `json:"duration,omitempty"`
	Saved    int64   `json:"saved"` // 保存时间, Unix 毫秒
	Size     int64   `json:"size"`  // 占用的字节数; 文章连图片一起算
}

type libraryView struct {
	Dir   string      `json:"dir"` // 现在的下载位置
	Items []savedItem `json:"items"`
}

type library struct {
	file   string
	mu     sync.Mutex
	loaded bool
	items  []savedItem // 新保存的在前
}

func newLibrary(file string) *library { return &library{file: file} }

// loadLocked 第一次用到时读出列表。读不懂的当作空的; 读不到 (如没有权限) 时返回错误, 不去覆盖它。
func (l *library) loadLocked() error {
	if l.loaded {
		return nil
	}
	b, err := os.ReadFile(l.file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil {
		if err := json.Unmarshal(b, &l.items); err != nil {
			log.Printf("read %s: %v", l.file, err)
			l.items = nil
		}
	}
	l.loaded = true
	return nil
}

// storeLocked 写出列表: 先写临时文件再换上, 中途退出不会留下半个文件。
func (l *library) storeLocked() error {
	b, err := json.Marshal(l.items)
	if err != nil {
		return err
	}
	tmp := l.file + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, l.file)
}

// add 把保存好的条目加进列表; 同一个文件只留最近一次的。
func (l *library) add(saved string, m sdk.MediaInfo) error {
	sum := md5.Sum([]byte(saved))
	it := savedItem{
		ID:       hex.EncodeToString(sum[:]),
		Path:     saved,
		File:     filepath.Base(saved),
		Kind:     contentKind(m),
		Title:    firstNonEmpty(entryTitle(m), strings.TrimSuffix(filepath.Base(saved), filepath.Ext(saved))),
		Author:   m.Author,
		Source:   firstNonEmpty(m.SourcePlatform, m.Domain),
		URL:      firstNonEmpty(m.CanonicalURL, m.Url),
		Duration: m.Duration,
		Saved:    time.Now().UnixMilli(),
		Size:     savedSize(saved),
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.loadLocked(); err != nil {
		return err
	}
	l.items = slices.DeleteFunc(l.items, func(x savedItem) bool { return x.ID == it.ID })
	l.items = slices.Insert(l.items, 0, it)
	return l.storeLocked()
}

// list 列出文件还在的条目, 新保存的在前。文件被删掉或移走的项从列表里去掉; 连所在的文件夹都不在时
// 只是不列出, 多半是移动硬盘没有接上, 接上后照旧列出。
func (l *library) list() ([]savedItem, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.loadLocked(); err != nil {
		return nil, err
	}
	shown, keep := []savedItem{}, []savedItem{}
	for _, it := range l.items {
		_, err := os.Stat(it.Path)
		if err == nil {
			shown = append(shown, it)
		} else if _, dirErr := os.Stat(filepath.Dir(it.Path)); errors.Is(err, fs.ErrNotExist) && dirErr == nil {
			continue
		}
		keep = append(keep, it)
	}
	if len(keep) != len(l.items) {
		l.items = keep
		if err := l.storeLocked(); err != nil {
			log.Printf("write %s: %v", l.file, err)
		}
	}
	return shown, nil
}

// path 按 id 找到「已下载」里一项的文件。界面只能指定列表里有的, 不能给出任意路径。
func (l *library) path(id string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.loadLocked(); err != nil {
		return "", err
	}
	i := slices.IndexFunc(l.items, func(x savedItem) bool { return x.ID == id })
	if i < 0 {
		return "", errors.New(lang.T("没有这一项", "No such item"))
	}
	if _, err := os.Stat(l.items[i].Path); err != nil {
		return "", errFileMoved()
	}
	return l.items[i].Path, nil
}

// savedSize 是保存的内容占用的字节数; 文章连同「名称_files」里的图片一起算。
func savedSize(saved string) int64 {
	var n int64
	if fi, err := os.Stat(saved); err == nil {
		n = fi.Size()
	}
	if stem, ok := strings.CutSuffix(saved, ".html"); ok {
		files, _ := os.ReadDir(stem + "_files")
		for _, f := range files {
			if fi, err := f.Info(); err == nil && fi.Mode().IsRegular() {
				n += fi.Size()
			}
		}
	}
	return n
}

// kindByExt 按扩展名判断类型, 给适配器没报类型的条目用。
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
