package app

import (
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// maxEntries 是列表最多保留的条目数, 超出时丢弃最早的未保存条目。
const maxEntries = 1000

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
	// Preview 表示存着截下的图片, 界面经 /api/items/{id}/preview 取来当缩略图。
	Preview bool `json:"preview"`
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
	contents map[string][]byte                // 适配器经 SaveContent 存下的正文
	marks    map[string]bool                  // 适配器的去重标记
	comments map[string]sdk.CommentEnrichment // 平台条目标识 → 评论区数据
	subs     map[chan event]struct{}

	previews     map[string][]byte // 资源捕获截下的图片, 按条目 Id
	previewOrder []string          // 截下的先后, 合计超出上限时先丢最早的
	previewBytes int               // previews 合计的字节数
}

func newStore() *store {
	return &store{
		byID:     map[string]*entry{},
		contents: map[string][]byte{},
		marks:    map[string]bool{},
		comments: map[string]sdk.CommentEnrichment{},
		subs:     map[chan event]struct{}{},
		previews: map[string][]byte{},
	}
}

func (s *store) subscribe() chan event {
	ch := make(chan event, 64)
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

// add 加入一个新条目; 同一 Id 已经在列表里时不重复加入, 只合并「已播放」。
func (s *store) add(m sdk.MediaInfo, played bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.byID[m.Id]; ok {
		if played && !e.Played {
			e.Played = true
			s.publishLocked(event{"entry", *e})
		}
		return
	}
	e := &entry{Media: m, Played: played || m.Played, Added: time.Now()}
	_, e.Preview = s.previews[m.Id]
	s.entries = append([]*entry{e}, s.entries...)
	s.byID[m.Id] = e
	s.trimLocked()
	s.publishLocked(event{"entry", *e})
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
	s.trimLocked()
	s.publishLocked(event{"viewed", *e})
}

func (s *store) trimLocked() {
	for len(s.entries) > maxEntries {
		drop := -1
		for i := len(s.entries) - 1; i >= 0; i-- {
			if st := s.entries[i].State; st != "saving" && st != "saved" {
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

// clear 清空列表、去重标记与截下的图片, 刷新页面就能重新报出条目; 正在保存的条目保留。
func (s *store) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keep []*entry
	byID := map[string]*entry{}
	contents := map[string][]byte{}
	previews := map[string][]byte{}
	var order []string
	total := 0
	for _, e := range s.entries {
		if e.State == "saving" {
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
	s.previews, s.previewOrder, s.previewBytes = previews, order, total
	s.marks = map[string]bool{}
	s.publishLocked(event{Type: "cleared"})
}

// savePreview 存下资源捕获截下的图片。超过 maxPreviewBytes 的不存; 合计超过 maxPreviewTotal 时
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

// enrich 合并评论区数据: 这次没拿到的计数或列表保留上一次的值。返回合并后的结果。
func (s *store) enrich(externalID string, e sdk.CommentEnrichment) sdk.CommentEnrichment {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.comments[externalID]
	if e.CommentCount != nil {
		cur.CommentCount = e.CommentCount
	}
	if e.LikeCount != nil {
		cur.LikeCount = e.LikeCount
	}
	if e.ShareCount != nil {
		cur.ShareCount = e.ShareCount
	}
	if e.FavCount != nil {
		cur.FavCount = e.FavCount
	}
	if e.ReadCount != nil {
		cur.ReadCount = e.ReadCount
	}
	if e.Comments != nil {
		cur.Comments = e.Comments
	}
	s.comments[externalID] = cur
	return cur
}

func (s *store) commentsFor(externalID string) (sdk.CommentEnrichment, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.comments[externalID]
	return c, ok
}
