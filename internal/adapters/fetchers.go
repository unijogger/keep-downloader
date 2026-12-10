package adapters

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/unijogger/keep-downloader/internal/fetch"
	"github.com/unijogger/keep-downloader/internal/lang"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

// 需要自己下载的适配器: 视频号视频要解密并选画质, YouTube 与哔哩哔哩交给 yt-dlp 合并分轨。
// 其余条目带着签名地址与请求头, 由外壳的通用下载器处理。

// Fetch 下载并解密视频号视频; 图集与文章的正文已经经 SaveContent 交给外壳, 不在这里下载。
func (p *WxVideoPlugin) Fetch(ctx context.Context, m sdk.MediaInfo, dir, fileName string, progress func(string)) (string, bool, error) {
	if m.Classify != "video" {
		return "", false, nil
	}
	headers := fetch.HeadersFromOtherData(m.OtherData[sdk.OtherKeyHeaders])
	path, err := fetch.FetchWxVideo(ctx, m.Url, m.OtherData[wxOtherFileFormats], m.OtherData[wxOtherDecodeKey],
		headers, filepath.Join(dir, fileName), progress)
	return path, true, err
}

// Fetch 用 yt-dlp 下载 YouTube 视频。
func (p *YoutubePlugin) Fetch(ctx context.Context, m sdk.MediaInfo, dir, fileName string, progress func(string)) (string, bool, error) {
	if m.Classify != "video" {
		return "", false, nil
	}
	path, err := fetch.DownloadPage(ctx, fetch.Page{
		Adapter: youtubeInfo.Name, URL: pageURL(m), Dir: dir, Name: baseName(fileName),
		// 字幕每个视频最多取两条: 原生语言轨与 zh-Hans。原生语言轨在前: 被限流的多是机器翻译出的
		// zh-Hans, yt-dlp 停在它那里时, 已经存下的原生语言轨还在。字幕接口对共享出口 IP 的配额很低,
		// 多取会让 IP 被限流很久; 翻译轨的跳过参数对自动字幕不起作用, 所以不能列太多语言。
		Subtitles:    ".*-orig,zh-Hans",
		SubtitleArgs: []string{"--sleep-subtitles", "1", "--extractor-args", "youtube:skip=translated_subs"},
		Hint:         youtubeErrHint,
	}, progress)
	return path, true, err
}

// Fetch 用 yt-dlp 下载哔哩哔哩视频。
func (p *BilibiliPlugin) Fetch(ctx context.Context, m sdk.MediaInfo, dir, fileName string, progress func(string)) (string, bool, error) {
	if m.Classify != "video" {
		return "", false, nil
	}
	path, err := fetch.DownloadPage(ctx, fetch.Page{
		Adapter: bilibiliInfo.Name, URL: pageURL(m), Dir: dir, Name: baseName(fileName),
		Direct: true, // 国内直连
		// 有登录 cookie 才能下 480P 以上, 也才有字幕; 弹幕轨不匹配这些语言, 自然排除。
		Subtitles: "zh.*,ai-zh,en.*",
		Hint:      bilibiliErrHint,
	}, progress)
	return path, true, err
}

func youtubeErrHint(stderr string) string {
	if strings.Contains(stderr, "confirm you") || strings.Contains(stderr, "not a bot") {
		return lang.T("YouTube 要求验证不是机器人: 请在浏览器里登录 YouTube 后再播放一次这个视频",
			"YouTube wants to confirm you're not a bot: sign in to YouTube in the browser, then play this video again")
	}
	return ""
}

func bilibiliErrHint(stderr string) string {
	switch {
	case strings.Contains(stderr, "-352") || strings.Contains(stderr, "risk"):
		return lang.T("哔哩哔哩风控拦截: 请在浏览器里登录哔哩哔哩后再播放一次这个视频",
			"Bilibili blocked the request: sign in to Bilibili in the browser, then play this video again")
	case strings.Contains(stderr, "VIP") || strings.Contains(stderr, "大会员"):
		return lang.T("这个视频需要大会员: 请用开通了大会员的账号在浏览器里登录后再试",
			"This video needs a Bilibili premium membership: sign in with a premium account in the browser, then try again")
	}
	return ""
}

func pageURL(m sdk.MediaInfo) string {
	if m.CanonicalURL != "" {
		return m.CanonicalURL
	}
	return m.Url
}

func baseName(fileName string) string {
	return strings.TrimSuffix(fileName, filepath.Ext(fileName))
}

var (
	_ sdk.Fetcher = (*WxVideoPlugin)(nil)
	_ sdk.Fetcher = (*YoutubePlugin)(nil)
	_ sdk.Fetcher = (*BilibiliPlugin)(nil)
)
