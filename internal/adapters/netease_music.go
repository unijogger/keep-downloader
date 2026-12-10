// netease_music.go —— 网易云音乐适配器: 元数据增强.
//
// 分工：
//   - 音频本身是播放时经过代理的 CDN 流, 本适配器不处理它。
//   - 本 plugin 拦三个 JSON API 合并出富 MediaInfo (audio):
//     /song/detail              → 曲名 / 歌手 / 专辑 / 封面 / 时长 / 发行时间
//     /song/enhance/player/url  → 签名 CDN 音频地址 + 码率 + 格式 (按 songId 合并)
//     /song/lyric               → 歌词 (id 取自请求 query)
//     三者按 songId 在内存里合并; 拿到地址即 Send("newResources")。
//
// 为什么不用 JS 注入: 网易云这些是普通 JSON HTTP 响应 (weapi 加密请求参数, 响应明文),
// 用户已登录浏览器发起, 明文流过代理 —— 直接读响应体即可。
//
// 字段路径来源: 网易云 web weapi/api 响应结构。**私有 API 字段路径会变** ——
// 路径集中在各 parse* 顶部, 真机抓一份响应即可校正。
package adapters

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/unijogger/keep-downloader/internal/lang"
	"github.com/unijogger/keep-downloader/internal/sdk"

	"github.com/elazarl/goproxy"
)

type NeteaseMusicPlugin struct {
	bridge *sdk.Bridge

	mu         sync.Mutex
	pending    map[string]*neteaseSong // songID → 累积中的元数据
	lastSongID string                  // 最近一首歌 id；歌词请求 id 在加密 body 里取不到，用它兜底

	// pendingLyric 暂存"还不知道归属哪首歌"的歌词 (weapi /song/lyric 的 id 在加密 body 里,
	// 且可能先于 song/detail 到达 → 此刻 lastSongID 还是上一首). 等本批次的 song/detail /
	// player/url 建立当前歌曲身份时再挂上, 使歌词归属与到达顺序无关。
	pendingLyric string
}

func init() { Register(&NeteaseMusicPlugin{pending: map[string]*neteaseSong{}}) }

var neteaseMusicInfo = sdk.Info{
	Name:       "netease_music",
	Title:      sdk.Text{ZH: "网易云音乐", EN: "NetEase Cloud Music"},
	Desc:       sdk.Text{ZH: "播放过的歌曲与 MV", EN: "Songs you play and music videos"},
	Platform:   "netease_music",
	Examples:   []string{"https://music.163.com/weapi/song/enhance/player/url"},
	Sites:      []string{"music.163.com"},
	MediaSites: []string{"music.163.com", "music.126.net", "vod.126.net"},
}

func (*NeteaseMusicPlugin) Info() sdk.Info { return neteaseMusicInfo }

func (p *NeteaseMusicPlugin) SetBridge(bridge *sdk.Bridge) { p.bridge = bridge }

func (p *NeteaseMusicPlugin) OnRequest(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	return nil, nil
}

func (p *NeteaseMusicPlugin) Matches(host, path string) bool {
	if !sdk.OnSite(host, "music.163.com") {
		return false
	}
	return strings.Contains(path, "/song/detail") ||
		strings.Contains(path, "/song/enhance/player/url") ||
		strings.Contains(path, "/song/lyric") ||
		strings.Contains(path, "/play/mv/url") || // MV (音乐视频) 播放地址
		strings.Contains(path, "/mv/detail") // MV 元数据 (标题/歌手/封面)
}

func (p *NeteaseMusicPlugin) OnResponse(resp *http.Response, ctx *goproxy.ProxyCtx) *http.Response {
	if resp == nil || resp.Request == nil || resp.StatusCode != 200 || resp.Body == nil {
		return nil
	}
	body, err := sdk.ReadBody(resp, maxBody)
	if err != nil {
		return nil
	}

	path := resp.Request.URL.Path
	switch {
	case strings.Contains(path, "/play/mv/url"):
		safeGo(func() { p.handleMVURL(body) })
	case strings.Contains(path, "/song/enhance/player/url"):
		safeGo(func() { p.handlePlayerURL(body) })
	case strings.Contains(path, "/song/detail"):
		safeGo(func() { p.handleSongDetail(body) })
	case strings.Contains(path, "/song/lyric"):
		id := resp.Request.URL.Query().Get("id")
		safeGo(func() { p.handleLyric(id, body) })
	}
	return nil // 旁路嗅探, 不接管响应
}

// neteaseSong 是按 songID 合并的累积态。任一来源先到先填, 拿到 url 即可发。
type neteaseSong struct {
	ID          string
	Name        string
	Artist      string
	Album       string
	CoverURL    string
	DurationSec float64
	PublishSec  int64
	URL         string // 签名 CDN 地址 (player/url)
	Suffix      string
	SizeBytes   float64
	Lyric       string
}

// ---- 纯解析 (可单测) --------------------------------------------------

type neteaseMeta struct {
	ID, Name, Artist, Album, CoverURL string
	DurationMs, PublishMs             int64
}

// parseNeteaseSongDetail: {songs:[{id,name,ar:[{name}],al:{name,picUrl},dt,publishTime}], code:200}
func parseNeteaseSongDetail(body []byte) []neteaseMeta {
	var root map[string]interface{}
	if err := json.Unmarshal(body, &root); err != nil {
		return nil
	}
	songs := jSlice(root, "songs")
	out := make([]neteaseMeta, 0, len(songs))
	for _, s := range songs {
		sm, ok := s.(map[string]interface{})
		if !ok {
			continue
		}
		var artists []string
		for _, a := range jSlice(sm, "ar") {
			if am, ok := a.(map[string]interface{}); ok {
				if n := jStr(am, "name"); n != "" {
					artists = append(artists, n)
				}
			}
		}
		al := jMap(sm, "al")
		out = append(out, neteaseMeta{
			ID:         neteaseID(sm["id"]),
			Name:       jStr(sm, "name"),
			Artist:     strings.Join(artists, " / "),
			Album:      jStr(al, "name"),
			CoverURL:   jStr(al, "picUrl"),
			DurationMs: int64(jFloat(sm, "dt")),
			PublishMs:  int64(jFloat(sm, "publishTime")),
		})
	}
	return out
}

type neteaseURL struct {
	ID, URL, Suffix string
	SizeBytes       float64
}

// parseNeteasePlayerURL: {data:[{id,url,type,br,size}], code:200}
func parseNeteasePlayerURL(body []byte) []neteaseURL {
	var root map[string]interface{}
	if err := json.Unmarshal(body, &root); err != nil {
		return nil
	}
	out := []neteaseURL{}
	for _, d := range jSlice(root, "data") {
		dm, ok := d.(map[string]interface{})
		if !ok {
			continue
		}
		url := jStr(dm, "url")
		if url == "" {
			continue // 无版权 / 需付费时 url 为空
		}
		suffix := ".mp3"
		if t := jStr(dm, "type"); t != "" {
			suffix = "." + strings.ToLower(t)
		}
		out = append(out, neteaseURL{ID: neteaseID(dm["id"]), URL: url, Suffix: suffix, SizeBytes: jFloat(dm, "size")})
	}
	return out
}

type neteaseMVURL struct {
	ID         string
	URL        string
	Resolution int
	SizeBytes  float64
}

// parseNeteaseMVURL: {code:200, data:{id, url, r(分辨率), size, fee}}。
// MV url 响应一次给齐 url+id+size, 无需多接口合并 (区别于歌曲音频)。
func parseNeteaseMVURL(body []byte) *neteaseMVURL {
	var root map[string]interface{}
	if err := json.Unmarshal(body, &root); err != nil {
		return nil
	}
	d := jMap(root, "data")
	u := jStr(d, "url")
	if u == "" {
		return nil // 无版权 / 付费未购时 url 空
	}
	return &neteaseMVURL{
		ID:         neteaseID(d["id"]),
		URL:        u,
		Resolution: jInt(d, "r"),
		SizeBytes:  jFloat(d, "size"),
	}
}

// parseNeteaseLyric: {lrc:{lyric:"..."}, ...}
func parseNeteaseLyric(body []byte) string {
	var root map[string]interface{}
	if err := json.Unmarshal(body, &root); err != nil {
		return ""
	}
	return jStr(jMap(root, "lrc"), "lyric")
}

// neteaseID 把 song id 统一成字符串 (JSON number 解成 float64, 也可能本就是 string)。
func neteaseID(v interface{}) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatInt(int64(x), 10)
	default:
		return ""
	}
}

// ---- 合并 + 发射 ------------------------------------------------------

func (p *NeteaseMusicPlugin) song(id string) *neteaseSong {
	s := p.pending[id]
	if s == nil {
		s = &neteaseSong{ID: id}
		p.pending[id] = s
	}
	return s
}

func (p *NeteaseMusicPlugin) handleSongDetail(body []byte) {
	metas := parseNeteaseSongDetail(body)
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, m := range metas {
		if m.ID == "" {
			continue
		}
		p.lastSongID = m.ID
		s := p.song(m.ID)
		s.Name, s.Artist, s.Album, s.CoverURL = m.Name, m.Artist, m.Album, m.CoverURL
		s.DurationSec = float64(m.DurationMs) / 1000.0
		if m.PublishMs > 0 {
			s.PublishSec = m.PublishMs / 1000
		}
		p.attachPendingLyric(s) // 认领先到、暂存的歌词 (lyric 先于 detail 的情况)
		p.maybeEmit(s)
	}
}

func (p *NeteaseMusicPlugin) handlePlayerURL(body []byte) {
	urls := parseNeteasePlayerURL(body)
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, u := range urls {
		if u.ID == "" {
			continue
		}
		p.lastSongID = u.ID
		s := p.song(u.ID)
		s.URL, s.Suffix, s.SizeBytes = u.URL, u.Suffix, u.SizeBytes
		p.attachPendingLyric(s) // 认领先到、暂存的歌词 (lyric 先于 detail/url 的情况)
		p.maybeEmit(s)
	}
}

// handleMVURL: MV 播放地址响应 → 直接发一条 video MediaInfo。
// 拿到 /play/mv/url 响应 ≈ 用户在播放该 MV (与 douyin 的"流过即已播放"同理)。
// 标题/歌手需 /mv/detail 响应补 (那条还没拿到真实样本), 暂用占位, ExternalID=mvId 供后续 enrich。
func (p *NeteaseMusicPlugin) handleMVURL(body []byte) {
	mv := parseNeteaseMVURL(body)
	if mv == nil {
		return
	}
	sign := sdk.Md5(mv.URL)
	if !claim(p.bridge, sign) {
		return
	}
	res := sdk.MediaInfo{
		Id:             sdk.NewID(),
		Url:            mv.URL,
		UrlSign:        sign,
		Size:           mv.SizeBytes,
		Height:         mv.Resolution,
		Domain:         sdk.GetTopLevelDomain(mv.URL),
		Classify:       "video",
		Suffix:         ".mp4",
		Status:         sdk.DownloadStatusReady,
		ContentType:    "video/mp4",
		SourcePlatform: "netease_music",
		Description:    lang.T("网易云 MV", "NetEase Cloud Music MV"), // /mv/detail 到达后可 enrich 真实标题/歌手
		ExternalID:     mv.ID,
		ContentKey:     "netease-mv:" + mv.ID, // 每次播放、换清晰度给的地址都不同
		CanonicalURL:   "https://music.163.com/mv?id=" + mv.ID,
		Played:         true,
		OtherData:      map[string]string{"media_kind": "mv"},
	}
	p.bridge.Report(res)
}

func (p *NeteaseMusicPlugin) handleLyric(id string, body []byte) {
	lyric := parseNeteaseLyric(body)
	if lyric == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if id == "" {
		id = p.lastSongID // weapi lyric 请求 id 在加密 body，query 取不到，用最近一首歌兜底
	}
	if id == "" {
		return
	}
	// 只有当 lastSongID 指向的歌"还没发射"(即正是当前正在组装的这首) 时, 直接归属才可靠。
	// 否则 (id 为空, 或该歌已发射 = 本条 lyric 先于 song/detail 到达, lastSongID 还是上一首)
	// 先暂存, 等本批次的 song/detail / player/url 到达再 attachPendingLyric 认领。
	if id != "" && !p.songEmitted(id) {
		s := p.song(id)
		if s.Lyric == "" {
			s.Lyric = lyric
		}
		p.maybeEmit(s)
		return
	}
	p.pendingLyric = lyric
}

// songEmitted: 该 songID 是否已发过 newResources (按 song 级去重标记判断)。
func (p *NeteaseMusicPlugin) songEmitted(id string) bool {
	return p.bridge.MediaIsMarked(sdk.Md5("netease-song:" + id))
}

// attachPendingLyric 在持锁下调用: 若这首歌还没歌词而有暂存歌词, 认领之 (消费掉)。
func (p *NeteaseMusicPlugin) attachPendingLyric(s *neteaseSong) {
	if s.Lyric == "" && p.pendingLyric != "" {
		s.Lyric = p.pendingLyric
		p.pendingLyric = ""
	}
}

// maybeEmit 在持锁下调用: 有 URL 就发, 元数据尽力而为。去重按 URL (MediaIsMarked):
// 同一签名 URL 只发一次; 换首歌 / 隔久换新 URL 会重新发。
func (p *NeteaseMusicPlugin) maybeEmit(s *neteaseSong) {
	if s.URL == "" {
		return
	}
	urlSign := sdk.Md5(s.URL)
	// 始终登记该 CDN url: 即便本次因同歌已发过而不再重发, 也标记, 防止通用插件
	// 把浏览器真正播放的这条音频当独立资源另报一条.
	p.bridge.MarkMedia(urlSign)
	// 按 songId 去重 (而非 url): 网易云 web 常对同一首歌多次请求 /song/enhance/player/url,
	// 每次返回不同 CDN 节点 + 不同签名地址 (m704 / m804 …), url 各异但是同一首歌 —— 按 url
	// 去重会漏 → 一次播放两条记录。用 MarkMedia 存 song 级标记, 宿主清空标记时
	// 一并复位, 与 url 去重语义一致 (清空后重播可重新列出)。
	songSign := sdk.Md5("netease-song:" + s.ID)
	if p.bridge.MediaIsMarked(songSign) {
		return
	}
	id := sdk.NewID()
	other := map[string]string{}
	if s.Album != "" {
		other["album"] = s.Album
	}
	if s.Lyric != "" {
		other["lyrics"] = s.Lyric
	}
	res := sdk.MediaInfo{
		Id:             id,
		Url:            s.URL,
		UrlSign:        urlSign,
		Size:           s.SizeBytes,
		CoverUrl:       s.CoverURL,
		Domain:         sdk.GetTopLevelDomain(s.URL),
		Classify:       "audio",
		Suffix:         s.Suffix,
		Status:         sdk.DownloadStatusReady,
		ContentType:    "audio/mpeg",
		SourcePlatform: "netease_music",
		Description:    s.Name,
		Author:         s.Artist,
		Duration:       s.DurationSec,
		PublishTime:    s.PublishSec,
		ExternalID:     s.ID,
		CanonicalURL:   "https://music.163.com/song?id=" + s.ID,
		// 条目只在拿到播放地址 (/song/enhance/player/url) 后报出, 网页只在开始播放一首歌时请求它;
		// 歌曲详情与歌词单独到达时不报出。所以报出即播放过。
		Played:    true,
		OtherData: other,
	}
	p.bridge.MarkMedia(songSign) // urlSign 已在函数开头登记
	p.bridge.Report(res)
}
