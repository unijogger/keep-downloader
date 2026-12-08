package adapters

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/unijogger/keep-downloader/internal/fetch"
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
	path, err := fetch.DownloadYouTube(ctx, pageURL(m), dir, baseName(fileName), progress)
	return path, true, err
}

// Fetch 用 yt-dlp 下载哔哩哔哩视频。
func (p *BilibiliPlugin) Fetch(ctx context.Context, m sdk.MediaInfo, dir, fileName string, progress func(string)) (string, bool, error) {
	if m.Classify != "video" {
		return "", false, nil
	}
	path, err := fetch.DownloadBilibili(ctx, pageURL(m), dir, baseName(fileName), progress)
	return path, true, err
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
