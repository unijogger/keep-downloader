package adapters

import (
	"strings"
	"testing"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

func TestWxVideoGalleryUsesOneArticleCapture(t *testing.T) {
	var events []sdk.MediaInfo
	bridge := newTestBridge(&events)
	var viewed sdk.MediaInfo
	send := bridge.Send
	bridge.Send = func(event string, data interface{}) {
		if event == "galleryViewed" {
			viewed = data.(sdk.MediaInfo)
			return
		}
		send(event, data)
	}
	var savedID, savedHTML string
	bridge.SaveContent = func(id string, content []byte) {
		savedID, savedHTML = id, string(content)
	}
	plugin := &WxVideoPlugin{bridge: bridge}
	feed := []byte(`{
		"id":"12345678901234567890",
		"contact":{"nickname":"Author"},
		"shareUrl":"https://channels.weixin.qq.com/web/pages/feed?oid=gallery",
		"objectDesc":{"mediaType":2,"description":"A < B\nGallery","media":[
			{"mediaType":9,"url":"http://finder.video.qq.com/251/20304/stodownload?token=one&picformat=500"},
			{"mediaType":9,"fullCoverUrl":"https://finder.video.qq.com/251/20304/stodownload?token=two"}
		]}
	}`)
	plugin.handleMedia(feed, false)
	plugin.handleMedia(feed, true)
	if len(events) != 1 {
		t.Fatalf("gallery reported twice: want one capture, got %d", len(events))
	}
	got := events[0]
	if viewed.Id == "" || viewed.Id != got.Id || viewed.UrlSign != got.UrlSign || viewed.CoverUrl == "" {
		t.Fatalf("viewed event should identify and describe the gallery already in the list: %+v", viewed)
	}
	if got.Id == "" || got.Id != savedID || got.Classify != "article" || got.OtherData["media_kind"] != "gallery" || got.OtherData[wxOtherDecodeKey] != "" || got.Url != got.CanonicalURL || got.Author != "Author" {
		t.Fatalf("gallery should use the existing article save flow: %+v", got)
	}
	first := strings.Index(savedHTML, `src="https://finder.video.qq.com/251/20304/stodownload?token=one&amp;picformat=500"`)
	second := strings.Index(savedHTML, `src="https://finder.video.qq.com/251/20304/stodownload?token=two"`)
	if first < 0 || second <= first || !strings.Contains(savedHTML, "<p>A &lt; B<br/>Gallery</p>") {
		t.Fatalf("gallery lost its image order, signed parameters, or caption: %s", savedHTML)
	}
}
