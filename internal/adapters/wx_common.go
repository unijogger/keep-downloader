// wx_common.go —— 微信生态 plugin 共享 helper.
//
// 当前只放 buildEmptyResponse (wx_video / wx_article 注入脚本回报 endpoint 都用).
// 其他 wx-specific helper (pickWxExternalID / getWechatId / parseArticleCommentEnrichment)
// 各自只被一个 plugin 用, 放在对应 plugin 文件内.
package adapters

import (
	"io"
	"net/http"
	"strings"
)

// buildEmptyResponse 给注入脚本的 fetch /keep-downloader/wechat?type=N 报告端点返回一个
// 200 text/plain 空 body. 注入脚本只在乎调用成功, 不读 body.
//
// 不挂任何 plugin struct — 多个 wx_* plugin 都用, package-level 函数共享.
func buildEmptyResponse(r *http.Request) *http.Response {
	body := "The content does not exist"
	resp := &http.Response{
		Status:        http.StatusText(http.StatusOK),
		StatusCode:    http.StatusOK,
		Header:        make(http.Header),
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       r,
	}
	resp.Header.Set("Content-Type", "text/plain; charset=utf-8")
	return resp
}

// wxOtherDecodeKey 是视频号解密参数在 MediaInfo.OtherData 里的键; 保存时由 Fetch 读取。
const wxOtherDecodeKey = "decode_key"

// wxOtherFileFormats 是视频号各画质档在 OtherData 里的键, 以 # 分隔。
const wxOtherFileFormats = "wx_file_formats"
