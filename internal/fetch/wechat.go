package fetch

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/unijogger/keep-downloader/internal/lang"
)

// WxVideoURL 按画质档改写视频号视频地址。
//
// quality 1 只保留 encfilekey 与 token 两个参数, 视频号据此返回最高码率;
// 2–4 依次取页面给出的画质列表 formats (以 # 分隔) 的第一档、中间一档、最后一档;
// 0 或拿不到画质列表时原样返回。非 qq.com 的地址原样返回。
func WxVideoURL(rawURL, formats string, quality int) string {
	if !strings.Contains(rawURL, "qq.com") {
		return rawURL
	}
	if quality == 1 {
		u, err := url.Parse(rawURL)
		if err != nil {
			return rawURL
		}
		q := u.Query()
		if !q.Has("encfilekey") || !q.Has("token") {
			return rawURL
		}
		return u.Scheme + "://" + u.Host + "/" + strings.TrimPrefix(u.Path, "/") +
			"?encfilekey=" + q.Get("encfilekey") + "&token=" + q.Get("token")
	}
	if quality >= 2 && quality <= 4 && formats != "" {
		f := strings.Split(formats, "#")
		pick := []string{f[0], f[len(f)/2], f[len(f)-1]}[quality-2]
		return rawURL + "&X-snsvideoflag=" + pick
	}
	return rawURL
}

// FetchWxVideo 下载一条视频号视频并解密, 返回文件路径。decodeKey 为空表示视频没有加密。
func FetchWxVideo(ctx context.Context, rawURL, formats, decodeKey string, headers map[string]string, path string, progress func(string)) (string, error) {
	u := WxVideoURL(rawURL, formats, quality())
	final, err := Download(ctx, u, path, Options{
		Headers: headers,
		Proxy:   genericProxyURL(),
		Progress: func(done, total int64) {
			if progress != nil && total > 0 {
				progress(fmt.Sprintf("%d%%", done*100/total))
			}
		},
	})
	if err != nil {
		return "", err
	}
	// 先判断拿回来的是不是视频, 再解密: 网页被异或之后就认不出来了。
	if err := CheckMediaFile(final, lang.T("视频", "video")); err != nil {
		return "", err
	}
	if decodeKey != "" {
		if progress != nil {
			progress(lang.T("解密中", "Decrypting"))
		}
		if err := DecryptWxVideo(final, decodeKey); err != nil {
			return "", fmt.Errorf(lang.T("解密失败: %w", "decryption failed: %w"), err)
		}
	}
	return final, nil
}
