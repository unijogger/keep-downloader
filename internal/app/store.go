package app

import (
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// maxEntries 与 maxAssets 是「可下载」与「素材」各自最多保留的条目数, 超出时丢弃最早的未保存条目。
// 分开计: 一个网页就有几十张图片, 合在一起会把视频与文章挤掉。
const (
	maxEntries = 1000
	maxAssets  = 1000
)

// assetMark 是网页图片的去重标记的前缀。「可下载」与「素材」分开清空, 各清各的标记。
const assetMark = "asset:"

// eventBuffer 是每个界面连接积压的事件数。打开一个图片多的网页时, 一下子有上百个条目。
const eventBuffer = 1024

// maxPreviewBytes 是一张截下的图片最多保留的字节数, 更大的不留, 下载时再从网上取。
const maxPreviewBytes = 10 << 20

// maxPreviewTotal 是截下的图片合计最多占用的内存, 超出时先丢最早截下的。测试里会调小。
var maxPreviewTotal = 200 << 20

// entry 是列表里的一个条目: 适配器报出的 MediaInfo, 加上保存状态。
type entry struct {
	Media    sdk.MediaInfo `json:"media"`
	Played   bool          `json:"played"`   // 用户播放过或打开过
	State    string        `json:"state"`    // "" 未保存, saving, saved, error
	Progress string        `json:"progress"` // 保存中的进度文字
	Queued   bool          `json:"queued"`   // 保存中, 但在等前面的保存完成
	Error    string        `json:"error"`
	Path     string        `json:"path"` // 保存后的文件或文件夹
	Added    time.Time     `json:"added"`
	// JustViewed 标出用户刚浏览的图集, 只有最近一个带这个标记。
	JustViewed bool `json:"just_viewed"`
	// Asset 表示条目是网页图片, 列在「素材」里; 其余的列在「可下载」里。
	Asset bool `json:"asset"`
	// Preview 表示存着截下的图片, 界面经 /api/items/{id}/preview 取来当缩略图。
	Preview bool `json:"preview"`

	outdated bool // 保存期间又读到了新内容, 保存完仍可以再下载
}

// event 推送给界面: 条目新增或变化 (entry)、条目移到列表最前面 (viewed, 刚浏览的图集)、
// 列表清空 (cleared)、代理开关等状态变化 (state)。
type event struct {
	Type string `json:"type"`
	Data any    `json:"data,omitempty"`
}

type store struct {
	mu       sync.Mutex
	entries  []*entry // 新的在前
	byID     map[string]*entry
	contents map[string][]byte // 适配器经 SaveContent 存下的正文
	marks    map[string]bool   // 适配器的去重标记
	subs     map[chan event]struct{}

	previews     map[string][]byte // 截下的网页图片, 按条目 Id
	previewOrder []string          // 截下的先后, 合计超出上限时先丢最早的
	previewBytes int               // previews 合计的字节数
}

func newStore() *store {
	return &store{
		byID:     map[string]*entry{},
		contents: map[string][]byte{},
		marks:    map[string]bool{},
		subs:     map[chan event]struct{}{},
		previews: map[string][]byte{},
	}
}

func (s *store) subscribe() chan event {
	ch := make(chan event, eventBuffer)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	return ch
}

func (s *store) unsubscribe(ch chan event) {
	s.mu.Lock()
	delete(s.subs, ch)
	s.mu.Unlock()
}

// publishLocked 把事件发给所有界面连接; 界面来不及读时丢弃, 界面重连后会重新拉取整个列表。
func (s *store) publishLocked(ev event) {
	for ch := range s.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (s *store) publish(ev event) {
	s.mu.Lock()
	s.publishLocked(ev)
	s.mu.Unlock()
}

// add 加入一个新条目; 同一 Id 已经在列表里时不重复加入, 只合并「已播放」。ContentKey 相同的是
// 同一内容换了地址, 也不重复加入, 而是换上新的地址, 播放与下载都要用它; 正在保存或已保存的不换。
func (s *store) add(m sdk.MediaInfo, played bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.byID[m.Id]
	if e == nil && m.ContentKey != "" {
		for _, x := range s.entries {
			if x.Media.ContentKey == m.ContentKey {
				e, m.Id = x, x.Media.Id
				break
			}
		}
	}
	if e != nil {
		changed := false
		if m.ContentKey != "" && m.Url != e.Media.Url && e.State != "saving" && e.State != "saved" {
			e.Media, changed = m, true
		}
		if (played || m.Played) && !e.Played {
			e.Played, changed = true, true
		}
		if changed {
			s.publishLocked(event{"entry", *e})
		}
		return
	}
	e = &entry{Media: m, Played: played || m.Played, Asset: isAsset(m), Added: time.Now()}
	_, e.Preview = s.previews[m.Id]
	s.entries = append([]*entry{e}, s.entries...)
	s.byID[m.Id] = e
	s.trimLocked(e.Asset)
	s.publishLocked(event{"entry", *e})
}

// refresh 换上已有条目的新内容。已经下载的变回可以下载: 下载的那份缺了后来读到的部分。
func (s *store) refresh(m sdk.MediaInfo) {
	s.update(m.Id, func(e *entry) {
		e.Media = m
		switch e.State {
		case "saved":
			e.State = ""
		case "saving":
			e.outdated = true
		}
	})
}

// view 处理用户刚浏览的图集: 不在列表里的先加入; 移到列表最前面, 算看过, 标为「刚浏览」。
// 「刚浏览」只留在最近一个图集上, 之前带着它的条目去掉标记。
func (s *store) view(m sdk.MediaInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.byID[m.Id]
	if ok {
		for i, x := range s.entries {
			if x == e {
				s.entries = append(s.entries[:i], s.entries[i+1:]...)
				break
			}
		}
	} else {
		e = &entry{Media: m, Added: time.Now()}
		_, e.Preview = s.previews[m.Id]
		s.byID[m.Id] = e
	}
	for _, x := range s.entries {
		if x.JustViewed {
			x.JustViewed = false
			s.publishLocked(event{"entry", *x})
		}
	}
	e.Played, e.JustViewed = true, true
	s.entries = append([]*entry{e}, s.entries...)
	s.trimLocked(e.Asset)
	s.publishLocked(event{"viewed", *e})
}

// isAsset 判断条目是不是网页图片, 即「其它资源」适配器报出的图片。
func isAsset(m sdk.MediaInfo) bool {
	return m.Classify == "image" && m.OtherData[sdk.OtherKeyAdapter] == resourcesName
}

// isCover 判断 rawURL 是不是某个条目的封面, 不看协议。
func (s *store) isCover(rawURL string) bool {
	_, want, _ := strings.Cut(rawURL, "://")
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		if _, cover, ok := strings.Cut(e.Media.CoverUrl, "://"); ok && cover == want {
			return true
		}
	}
	return false
}

// trimLocked 把「素材」(asset 为真) 或「可下载」的条目数压回上限以内。
func (s *store) trimLocked(asset bool) {
	n, limit := 0, maxEntries
	if asset {
		limit = maxAssets
	}
	for _, e := range s.entries {
		if e.Asset == asset {
			n++
		}
	}
	for ; n > limit; n-- {
		drop := -1
		for i := len(s.entries) - 1; i >= 0; i-- {
			if st := s.entries[i].State; s.entries[i].Asset == asset && st != "saving" && st != "saved" {
				drop = i
				break
			}
		}
		if drop < 0 {
			return
		}
		e := s.entries[drop]
		delete(s.byID, e.Media.Id)
		delete(s.contents, e.Media.Id)
		s.dropPreviewLocked(e.Media.Id)
		s.entries = append(s.entries[:drop], s.entries[drop+1:]...)
	}
}

var encFileKeyRe = regexp.MustCompile(`encfilekey=([^&]+)`)

// markPlayed 处理视频号的播放事件: 播放时的视频地址与报出条目时的地址查询参数不同,
// 按 encfilekey 或 UrlSign 对应到条目。
func (s *store) markPlayed(playedURL string) {
	if playedURL == "" {
		return
	}
	key := ""
	if m := encFileKeyRe.FindStringSubmatch(playedURL); m != nil {
		key = m[1]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		if e.Played {
			continue
		}
		if (key != "" && strings.Contains(e.Media.Url, key)) ||
			(e.Media.UrlSign != "" && strings.Contains(playedURL, e.Media.UrlSign)) {
			e.Played = true
			s.publishLocked(event{"entry", *e})
		}
	}
}

func (s *store) list() []entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]entry, len(s.entries))
	for i, e := range s.entries {
		out[i] = *e
	}
	return out
}

func (s *store) get(id string) (entry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.byID[id]
	if !ok {
		return entry{}, false
	}
	return *e, true
}

// update 修改一个条目并通知界面。
func (s *store) update(id string, fn func(*entry)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.byID[id]; ok {
		fn(e)
		s.publishLocked(event{"entry", *e})
	}
}

// clear 清空「素材」(asset 为真) 或「可下载」, 连同各自的去重标记与截下的图片, 刷新页面就能
// 重新报出条目; 另一个列表与正在保存的条目保留。
func (s *store) clear(asset bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keep []*entry
	byID := map[string]*entry{}
	contents := map[string][]byte{}
	previews := map[string][]byte{}
	var order []string
	total := 0
	for _, e := range s.entries {
		if e.Asset != asset || e.State == "saving" {
			keep = append(keep, e)
			byID[e.Media.Id] = e
			if c, ok := s.contents[e.Media.Id]; ok {
				contents[e.Media.Id] = c
			}
			if p, ok := s.previews[e.Media.Id]; ok {
				previews[e.Media.Id] = p
				order = append(order, e.Media.Id)
				total += len(p)
			}
		}
	}
	s.entries, s.byID, s.contents = keep, byID, contents
	slices.Reverse(order) // 条目新的在前, previewOrder 先截下的在前
	s.previews, s.previewOrder, s.previewBytes = previews, order, total
	for k := range s.marks {
		if strings.HasPrefix(k, assetMark) == asset {
			delete(s.marks, k)
		}
	}
	s.publishLocked(event{Type: "cleared"})
}

// savePreview 存下截下的网页图片。超过 maxPreviewBytes 的不存; 合计超过 maxPreviewTotal 时
// 先丢最早截下的, 那些条目下载时改为从网上取。
func (s *store) savePreview(id string, data []byte) {
	if id == "" || len(data) == 0 || len(data) > maxPreviewBytes {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropPreviewLocked(id)
	s.previews[id] = data
	s.previewOrder = append(s.previewOrder, id)
	s.previewBytes += len(data)
	for s.previewBytes > maxPreviewTotal && len(s.previewOrder) > 0 {
		old := s.previewOrder[0]
		s.previewOrder = s.previewOrder[1:]
		if old != id {
			s.dropPreviewLocked(old)
		}
	}
	// 随条目一起丢掉的图片还留着 Id, 积多了就整理一次。
	if len(s.previewOrder) > 2*len(s.previews)+64 {
		order := s.previewOrder[:0:0]
		for _, x := range s.previewOrder {
			if _, ok := s.previews[x]; ok {
				order = append(order, x)
			}
		}
		s.previewOrder = order
	}
	if e, ok := s.byID[id]; ok && !e.Preview {
		e.Preview = true
		s.publishLocked(event{"entry", *e})
	}
}

// dropPreviewLocked 丢掉一张截下的图片; 条目还在列表里时通知界面不再有缩略图。
// previewOrder 里留下的 Id 在轮到时跳过。
func (s *store) dropPreviewLocked(id string) {
	data, ok := s.previews[id]
	if !ok {
		return
	}
	delete(s.previews, id)
	s.previewBytes -= len(data)
	if e, ok := s.byID[id]; ok && e.Preview {
		e.Preview = false
		s.publishLocked(event{"entry", *e})
	}
}

func (s *store) preview(id string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.previews[id]
	return data, ok
}

func (s *store) saveContent(id string, data []byte) {
	s.mu.Lock()
	s.contents[id] = data
	s.mu.Unlock()
}

func (s *store) getContent(id string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.contents[id]
	return c, ok
}

func (s *store) marked(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.marks[key]
}

func (s *store) mark(key string) {
	s.mu.Lock()
	s.marks[key] = true
	s.mu.Unlock()
}
