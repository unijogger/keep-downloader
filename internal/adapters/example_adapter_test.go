package adapters

// 示例: 一个虚构的视频网站 video.example。打开视频页时, 网页请求 /api/post/detail, 返回的 JSON 里有标题、作者与视频地址。
//
// 写新的适配器时, 把这个文件复制成 <名称>.go, example_test.go 复制成 <名称>_test.go, 再改成自己的网站
// (docs/adapter-guide.md)。这两个文件以 _test.go 结尾, 只在测试里编译, 不会出现在发布的程序里。

import (
	"encoding/json"
	"net/http"

	"github.com/elazarl/goproxy"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

type ExamplePlugin struct{ bridge *sdk.Bridge }

// 正式的适配器在这里登记, 程序就会用上它:
//
//	func init() { Register(&ExamplePlugin{}) }

var exampleInfo = sdk.Info{
	Name:       "example",
	Title:      sdk.Text{ZH: "示例视频", EN: "Example Video"},
	Desc:       sdk.Text{ZH: "打开过的视频", EN: "Videos you open"},
	Platform:   "example",
	Examples:   []string{"https://www.video.example/api/post/detail"},
	Sites:      []string{"video.example"},
	MediaSites: []string{"video.example", "video-cdn.example"},
}

func (*ExamplePlugin) Info() sdk.Info            { return exampleInfo }
func (p *ExamplePlugin) SetBridge(b *sdk.Bridge) { p.bridge = b }
func (*ExamplePlugin) Matches(host, path string) bool {
	return sdk.OnSite(host, "video.example") && path == "/api/post/detail"
}

func (*ExamplePlugin) OnRequest(r *http.Request, _ *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	sdk.AcceptGzip(r) // 后面要读正文
	return nil, nil
}

func (p *ExamplePlugin) OnResponse(resp *http.Response, _ *goproxy.ProxyCtx) *http.Response {
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	body, err := sdk.ReadBody(resp, maxBody)
	if err != nil {
		p.bridge.Log("[example] 没有读出正文: " + err.Error())
		return nil
	}
	safeGo(func() { p.handle(body) }) // 解析放到后台, 不让浏览器等
	return nil
}

// examplePost 只写用得到的字段。
type examplePost struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Text     string  `json:"text"`
	Author   string  `json:"author"`
	Cover    string  `json:"cover"`
	Video    string  `json:"video"`
	Duration float64 `json:"duration"`
}

func (p *ExamplePlugin) handle(body []byte) {
	var post examplePost
	if err := json.Unmarshal(body, &post); err != nil || post.ID == "" || post.Video == "" {
		// 网站改版时, 靠这一行发现。不要把正文写进日志。
		p.bridge.Log("[example] 没有认出视频, 可能是网站改版了")
		return
	}
	if !claim(p.bridge, sdk.Md5("example:"+post.ID)) {
		return // 已经列出过
	}
	p.bridge.Report(sdk.MediaInfo{
		Url:          post.Video,
		Classify:     sdk.Video,
		Suffix:       ".mp4",
		Played:       true, // 这个接口只在打开视频页时请求
		Title:        post.Title,
		Description:  post.Text,
		Author:       post.Author,
		CoverUrl:     post.Cover,
		Duration:     post.Duration,
		ExternalID:   post.ID,
		CanonicalURL: "https://www.video.example/post/" + post.ID,
	})
}
