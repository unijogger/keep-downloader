package adapters

import "testing"

// TestIsWxCoverURL 验证封面图与视频流的判别: 把封面当视频下载会得到很小的坏文件。
// 封面走图片 CDN, 带 wxampicformat= 或 picformat=; 视频流 (/251/20302/) 不带。
func TestIsWxCoverURL(t *testing.T) {
	cover := "https://finder.video.qq.com/251/20304/stodownload?encfilekey=SAMPLEKEY1&token=abc&hy=SZ&idx=1&m=&scene=2&uzid=1&web=1&wxampicformat=500"
	coverPic := "https://finder.video.qq.com/251/20304/stodownload?encfilekey=SAMPLEKEY2&token=xyz&scene=2&picformat=200&wxampicformat=503"
	video := "https://finder.video.qq.com/251/20302/stodownload?encfilekey=SAMPLEKEY3&bizid=1023&dotrans=0&hy=SH&idx=1&m=&uzid=1&t=abc"

	if !isWxCoverURL(cover) {
		t.Error("封面图(wxampicformat)应判为 cover")
	}
	if !isWxCoverURL(coverPic) {
		t.Error("封面图(picformat)应判为 cover")
	}
	if isWxCoverURL(video) {
		t.Error("视频流(/20302/, 无图片格式参数)不应判为 cover")
	}
	if isWxCoverURL("") {
		t.Error("空串不应判为 cover")
	}
}
