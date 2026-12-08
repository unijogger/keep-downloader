package adapters

import (
	"strings"
	"testing"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

func TestNeteaseMatches(t *testing.T) {
	p := &NeteaseMusicPlugin{}
	cases := []struct {
		host, path string
		want       bool
	}{
		{"music.163.com", "/weapi/v3/song/detail", true},
		{"music.163.com", "/weapi/song/enhance/player/url/v1", true},
		{"interface.music.163.com", "/api/song/lyric", true},
		{"music.163.com", "/weapi/comment/resource", false},
		{"m###.music.126.net", "/abc.mp3", false}, // CDN 音频流本适配器不处理
		{"example.com", "/weapi/v3/song/detail", false},
	}
	for _, c := range cases {
		if got := p.Matches(c.host, c.path); got != c.want {
			t.Errorf("Matches(%q,%q)=%v want %v", c.host, c.path, got, c.want)
		}
	}
}

func TestParseNeteaseSongDetail(t *testing.T) {
	body := []byte(`{
		"songs": [{
			"id": 3000001,
			"name": "测试歌曲",
			"ar": [{"id": 1, "name": "歌手A"}, {"id": 2, "name": "歌手B"}],
			"al": {"id": 9, "name": "测试专辑", "picUrl": "https://p.music.126.net/cover.jpg"},
			"dt": 243000,
			"publishTime": 1577808000000
		}],
		"code": 200
	}`)
	metas := parseNeteaseSongDetail(body)
	if len(metas) != 1 {
		t.Fatalf("len=%d", len(metas))
	}
	m := metas[0]
	if m.ID != "3000001" {
		t.Errorf("ID=%q (number→string)", m.ID)
	}
	if m.Name != "测试歌曲" {
		t.Errorf("Name=%q", m.Name)
	}
	if m.Artist != "歌手A / 歌手B" {
		t.Errorf("Artist=%q want joined", m.Artist)
	}
	if m.Album != "测试专辑" || m.CoverURL != "https://p.music.126.net/cover.jpg" {
		t.Errorf("album=%q cover=%q", m.Album, m.CoverURL)
	}
	if m.DurationMs != 243000 || m.PublishMs != 1577808000000 {
		t.Errorf("dur=%d pub=%d", m.DurationMs, m.PublishMs)
	}
}

func TestParseNeteasePlayerURL(t *testing.T) {
	body := []byte(`{"data":[
		{"id": 3000001, "url": "https://m701.music.126.net/signed.mp3?auth=x", "type": "mp3", "br": 320000},
		{"id": 555, "url": "", "type": "flac"}
	], "code": 200}`)
	urls := parseNeteasePlayerURL(body)
	if len(urls) != 1 {
		t.Fatalf("len=%d (空 url 应被跳过)", len(urls))
	}
	if urls[0].ID != "3000001" || urls[0].Suffix != ".mp3" {
		t.Errorf("id=%q suffix=%q", urls[0].ID, urls[0].Suffix)
	}
	if urls[0].URL != "https://m701.music.126.net/signed.mp3?auth=x" {
		t.Errorf("url=%q", urls[0].URL)
	}
}

func TestParseNeteaseLyric(t *testing.T) {
	body := []byte(`{"lrc":{"version":1,"lyric":"[00:00.00] 第一行\n[00:05.00] 第二行"},"code":200}`)
	got := parseNeteaseLyric(body)
	if got != "[00:00.00] 第一行\n[00:05.00] 第二行" {
		t.Errorf("lyric=%q", got)
	}
	if parseNeteaseLyric([]byte(`{"code":200}`)) != "" {
		t.Error("missing lrc → empty")
	}
	if parseNeteaseLyric([]byte(`bad`)) != "" {
		t.Error("invalid json → empty")
	}
}

// 按 MV 地址接口响应的结构构造。
const sampleNeteaseMVBody = `{"code":200,"data":{"id":1000001,"url":"http://vodkgeyttp8.vod.126.net/cloudmusic/sample/mv/1000001/0123456789abcdef.mp4?wsSecret=00000000&wsTime=1767225600","r":1080,"size":80000000,"md5":"","code":200,"expi":3600,"fee":0,"mvFee":0,"st":0,"promotionVo":null,"msg":""}}`

func TestParseNeteaseMVURL(t *testing.T) {
	mv := parseNeteaseMVURL([]byte(sampleNeteaseMVBody))
	if mv == nil {
		t.Fatal("nil")
	}
	if mv.ID != "1000001" {
		t.Errorf("ID=%q (number→string)", mv.ID)
	}
	if mv.Resolution != 1080 {
		t.Errorf("Resolution=%d", mv.Resolution)
	}
	if mv.SizeBytes != 80000000 {
		t.Errorf("Size=%v", mv.SizeBytes)
	}
	if mv.URL == "" || mv.ID != "1000001" {
		t.Errorf("url=%q", mv.URL)
	}
	// 空 url (无版权) → nil
	if parseNeteaseMVURL([]byte(`{"code":200,"data":{"id":1,"url":""}}`)) != nil {
		t.Error("空 url 应 → nil")
	}

	// 第二个样本: url 路径里**没有** /mv/<id>/, 仍只靠 data.id 取 → 证明不依赖路径关联。
	mv2 := parseNeteaseMVURL([]byte(`{"code":200,"data":{"id":1000002,"url":"http://vodkgeyttp8.vod.126.net/cloudmusic/sample/core/fedcba9876543210.mp4?wsSecret=11111111&wsTime=1767225600","r":480,"size":30000000,"fee":0}}`))
	if mv2 == nil || mv2.ID != "1000002" || mv2.Resolution != 480 || mv2.SizeBytes != 30000000 {
		t.Errorf("第二样本解析失败: %+v", mv2)
	}
}

func TestNeteaseMVEmitsVideo(t *testing.T) {
	var sent []sdk.MediaInfo
	p := &NeteaseMusicPlugin{pending: map[string]*neteaseSong{}}
	p.bridge = newTestBridge(&sent)

	p.handleMVURL([]byte(sampleNeteaseMVBody))
	if len(sent) != 1 {
		t.Fatalf("应发 1 条 video, got %d", len(sent))
	}
	got := sent[0]
	if got.Classify != "video" || got.SourcePlatform != "netease_music" {
		t.Errorf("classify=%q platform=%q", got.Classify, got.SourcePlatform)
	}
	if got.ExternalID != "1000001" || got.Height != 1080 {
		t.Errorf("id=%q height=%d", got.ExternalID, got.Height)
	}
	if got.OtherData["media_kind"] != "mv" || !got.Played {
		t.Errorf("media_kind=%q played=%v", got.OtherData["media_kind"], got.Played)
	}

	// 同 MV 再来不重复发。
	p.handleMVURL([]byte(sampleNeteaseMVBody))
	if len(sent) != 1 {
		t.Errorf("不应重复, got %d", len(sent))
	}
}

// 按歌曲详情、播放地址、歌词三个接口响应的结构构造。
const (
	sampleSongDetailBody = `{"songs":[{"name":"示例歌曲(现场版)","id":2000001,"ar":[{"id":3001,"name":"示例歌手"}],"al":{"id":4001,"name":"示例专辑","picUrl":"https://p1.music.126.net/sample==/1000000000000000.jpg"},"dt":240000,"publishTime":946684800000}],"code":200}`
	samplePlayerURLBody  = `{"data":[{"id":2000001,"url":"http://m804.music.126.net/20260101000000/0000/jdyyaac/obj/sample/1000000000/0000/0000/0000/0123456789abcdef.m4a?vuutv=xxx","br":256000,"size":7000000,"type":"m4a","level":"exhigh","fee":1}],"code":200}`
	sampleLyricBody      = `{"sgc":false,"lrc":{"version":3,"lyric":"[00:00.00] 作词 : 某人\n[00:30.01]第一句歌词\n[00:55.10]第二句歌词\n"},"tlyric":{"version":0,"lyric":""},"code":200}`
)

// 全链路: detail → lyric(请求 id 为空, 靠 lastSongID 兜底) → player/url(发射)。
func TestNeteaseSongMerge(t *testing.T) {
	var sent []sdk.MediaInfo
	p := &NeteaseMusicPlugin{pending: map[string]*neteaseSong{}}
	p.bridge = newTestBridge(&sent)

	p.handleSongDetail([]byte(sampleSongDetailBody)) // 设 lastSongID=2000001
	p.handleLyric("", []byte(sampleLyricBody))       // id="" → 用 lastSongID 兜底
	if len(sent) != 0 {
		t.Fatal("还没 URL, 不应发")
	}
	p.handlePlayerURL([]byte(samplePlayerURLBody)) // URL 到 → 发射
	if len(sent) != 1 {
		t.Fatalf("应发 1 条, got %d", len(sent))
	}
	g := sent[0]
	if g.Classify != "audio" || g.SourcePlatform != "netease_music" || g.ExternalID != "2000001" {
		t.Errorf("classify=%q platform=%q id=%q", g.Classify, g.SourcePlatform, g.ExternalID)
	}
	if g.Description != "示例歌曲(现场版)" || g.Author != "示例歌手" {
		t.Errorf("name=%q artist=%q", g.Description, g.Author)
	}
	if g.OtherData["album"] != "示例专辑" {
		t.Errorf("album=%q", g.OtherData["album"])
	}
	if !strings.Contains(g.OtherData["lyrics"], "第一句歌词") {
		t.Errorf("lyrics 兜底关联失败: %q", g.OtherData["lyrics"])
	}
	if g.Suffix != ".m4a" {
		t.Errorf("suffix=%q (type m4a)", g.Suffix)
	}
	if g.Size != 7000000 {
		t.Errorf("Size=%v want 7000000 (条目的文件大小)", g.Size)
	}
	if g.Duration != 240 {
		t.Errorf("Duration=%v (dt 240000ms)", g.Duration)
	}
	if g.CoverUrl == "" || g.CanonicalURL != "https://music.163.com/song?id=2000001" {
		t.Errorf("cover=%q canonical=%q", g.CoverUrl, g.CanonicalURL)
	}
}

// 回归: 网易云 web 对同一首歌多次请求 /song/enhance/player/url, 每次返回不同 CDN 节点 +
// 不同签名地址 (同一首歌, m704 与 m804 两条 url, 同一 .m4a 对象)。
// 按 songId 去重 → 只发一条记录 (旧实现按 url 去重 → 发两条, 即"一次播放两条记录" bug)。
func TestNeteaseDedupSameSongDifferentSignedURL(t *testing.T) {
	var sent []sdk.MediaInfo
	p := &NeteaseMusicPlugin{pending: map[string]*neteaseSong{}}
	p.bridge = newTestBridge(&sent)

	p.handleSongDetail([]byte(`{"songs":[{"id":2000002,"name":"另一首歌","ar":[{"name":"另一位歌手"}],"al":{"name":"AL","picUrl":"c"},"dt":1000}]}`))
	// 第一次 player/url: m704 签名地址
	p.handlePlayerURL([]byte(`{"data":[{"id":2000002,"url":"http://m704.music.126.net/x/595.m4a?vuutv=AAA&authSecret=111","type":"m4a"}]}`))
	// 第二次 player/url: 同歌不同 CDN 节点 + 不同签名 (m804)
	p.handlePlayerURL([]byte(`{"data":[{"id":2000002,"url":"http://m804.music.126.net/x/595.m4a?vuutv=BBB&authSecret=222","type":"m4a"}]}`))

	if len(sent) != 1 {
		t.Fatalf("同一首歌 (不同签名 url) 应只发 1 条, got %d", len(sent))
	}
	if sent[0].Description != "另一首歌" || sent[0].Author != "另一位歌手" || sent[0].ExternalID != "2000002" {
		t.Errorf("元数据丢失: %+v", sent[0])
	}
}

// 回归: /song/lyric 先于 /song/detail 到达。
// weapi lyric 请求 id 在加密 body, 只能靠 lastSongID 兜底; 若此刻 lastSongID 还是上一首,
// 旧实现会把歌词误挂给上一首, 当前歌 lyric=空。新实现: lyric 先到时暂存, 等 detail/url
// 建立歌曲身份再认领 → 歌词与到达顺序无关。
func TestNeteaseLyricBeforeDetailStillAttaches(t *testing.T) {
	var sent []sdk.MediaInfo
	p := &NeteaseMusicPlugin{pending: map[string]*neteaseSong{}}
	p.bridge = newTestBridge(&sent)

	// 先播过一首别的歌 (建立一个"上一首" lastSongID), 让它已发射。
	p.handleSongDetail([]byte(`{"songs":[{"id":999,"name":"prev","ar":[{"name":"x"}],"al":{"name":"p"},"dt":1000}]}`))
	p.handlePlayerURL([]byte(`{"data":[{"id":999,"url":"https://x/prev.mp3","type":"mp3"}]}`))
	if len(sent) != 1 {
		t.Fatalf("上一首应已发射, got %d", len(sent))
	}

	// 现在播 另一首歌: lyric 先到 (id 为空 → 只会兜底到 lastSongID=999, 那首已发射)。
	p.handleLyric("", []byte(`{"lrc":{"lyric":"[00:00.00]作词 : 另一位歌手\n[00:30.01]另一首的歌词\n"}}`))
	// 随后 song/detail + player/url 到达, 建立 2000002 身份。
	p.handleSongDetail([]byte(`{"songs":[{"id":2000002,"name":"另一首歌","ar":[{"name":"另一位歌手"}],"al":{"name":"另一张专辑","picUrl":"c"},"dt":210000}]}`))
	p.handlePlayerURL([]byte(`{"data":[{"id":2000002,"url":"https://x/song2.m4a","type":"m4a"}]}`))

	// 找到 另一首歌 那条, 应带上歌词 (不是空)。
	var got *sdk.MediaInfo
	for i := range sent {
		if sent[i].ExternalID == "2000002" {
			got = &sent[i]
		}
	}
	if got == nil {
		t.Fatal("另一首歌 未发射")
	}
	if !strings.Contains(got.OtherData["lyrics"], "另一首的歌词") {
		t.Errorf("lyric 先于 detail 到达时歌词丢失: OtherData[lyrics]=%q", got.OtherData["lyrics"])
	}
	// 且不应把歌词误挂给上一首 (prev 已在第一次发射, 内容里不含歌词)。
	if strings.Contains(sent[0].OtherData["lyrics"], "另一首的歌词") {
		t.Error("歌词被误挂给上一首")
	}
}

func TestNeteaseIDCoercion(t *testing.T) {
	if neteaseID(float64(123)) != "123" {
		t.Error("float→string")
	}
	if neteaseID("abc") != "abc" {
		t.Error("string passthrough")
	}
	if neteaseID(nil) != "" {
		t.Error("nil→empty")
	}
}

// 合并逻辑: 元数据先到、URL 后到, 拿到 URL 才发, 且只发一次。
func TestNeteaseMergeEmitsOnceWhenURLArrives(t *testing.T) {
	var sent []sdk.MediaInfo
	p := &NeteaseMusicPlugin{pending: map[string]*neteaseSong{}}
	p.bridge = newTestBridge(&sent)

	p.handleSongDetail([]byte(`{"songs":[{"id":1,"name":"S","ar":[{"name":"A"}],"al":{"name":"AL","picUrl":"c"},"dt":1000}]}`))
	if len(sent) != 0 {
		t.Fatal("元数据先到但无 URL, 不应发")
	}
	p.handleLyric("1", []byte(`{"lrc":{"lyric":"L"}}`))
	if len(sent) != 0 {
		t.Fatal("仍无 URL, 不应发")
	}
	p.handlePlayerURL([]byte(`{"data":[{"id":1,"url":"https://x/s.mp3","type":"mp3"}]}`))
	if len(sent) != 1 {
		t.Fatalf("URL 到达应发 1 条, got %d", len(sent))
	}
	got := sent[0]
	if got.Classify != "audio" || got.Author != "A" || got.Description != "S" {
		t.Errorf("emitted=%+v", got)
	}
	if got.OtherData["album"] != "AL" || got.OtherData["lyrics"] != "L" {
		t.Errorf("otherData=%+v", got.OtherData)
	}
	if got.SourcePlatform != "netease_music" || got.ExternalID != "1" {
		t.Errorf("platform=%q ext=%q", got.SourcePlatform, got.ExternalID)
	}

	// 再次喂同一 URL, MediaIsMarked 命中 → 不重复发。
	p.handlePlayerURL([]byte(`{"data":[{"id":1,"url":"https://x/s.mp3","type":"mp3"}]}`))
	if len(sent) != 1 {
		t.Errorf("同 URL 不应重复发, got %d", len(sent))
	}
}
