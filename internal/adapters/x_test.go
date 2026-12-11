package adapters

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

const xFocusedPost = `{"__typename":"TweetWithVisibilityResults","tweet":{
  "__typename":"Tweet","rest_id":"100",
  "core":{"user_results":{"result":{"rest_id":"1","core":{"screen_name":"ali","name":"Ali"}}}},
  "legacy":{
    "full_text":"Short form", "created_at":"Wed Oct 10 20:19:24 +0000 2018",
    "extended_entities":{"media":[
      {"type":"photo","media_url_https":"https://pbs.twimg.com/media/photo?format=jpg&name=large","url":"https://t.co/photo"},
      {"type":"video","media_url_https":"https://pbs.twimg.com/media/poster.jpg","video_info":{"variants":[
        {"content_type":"video/mp4","bitrate":100,"url":"https://video.twimg.com/low.mp4"},
        {"content_type":"video/mp4","bitrate":200,"url":"https://video.twimg.com/high.mp4?tag=1&v=2"},
        {"content_type":"video/mp4","bitrate":300,"url":"https://video.twimg.com.example.org/invalid.mp4"},
        {"content_type":"application/x-mpegURL","url":"https://video.twimg.com/playlist.m3u8"}
      ]}},
      {"type":"animated_gif","media_url_https":"https://pbs.twimg.com/media/gif.jpg"}
    ]}
  },
  "note_tweet":{"note_tweet_results":{"result":{
    "text":"Full &amp; &lt;example&gt;\nhttps://t.co/link https://t.co/photo",
    "entity_set":{"urls":[{"url":"https://t.co/link","expanded_url":"https://example.org/long"}]}
  }}},
  "quoted_status_result":{"result":{"__typename":"Tweet","rest_id":"80","legacy":{"full_text":"The quoted post"}}}
}}`

const xThreadResponse = `{"data":{"threaded_conversation_with_injections_v2":{"instructions":[{"entries":[
  {"content":{"itemContent":{"tweet_results":{"result":` + xFocusedPost + `}}}},
  {"content":{"items":[
    {"item":{"itemContent":{"tweet_results":{"result":{"__typename":"Tweet","rest_id":"101","legacy":{"user_id_str":"1","in_reply_to_status_id_str":"100","full_text":"Continuation by the author"}}}}}},
    {"item":{"itemContent":{"tweet_results":{"result":{"__typename":"Tweet","rest_id":"102","legacy":{"user_id_str":"2","in_reply_to_status_id_str":"100","full_text":"Other person's reply"}}}}}}
  ]}}
]}]}}}`

func TestXCapturesFocusedThread(t *testing.T) {
	s := newShell(&XPlugin{})
	endpoint := `https://x.com/i/api/graphql/example/TweetDetail?variables=%7B%22focalTweetId%22%3A%22100%22%7D`
	if s.plugin.Matches("x.com", "/i/api/graphql/example/HomeTimeline") {
		t.Fatal("matched a timeline request")
	}
	s.get(t, endpoint, "application/json", xThreadResponse)
	m := s.wait(t, 1)[0]
	if m.Classify != sdk.Article || !m.Played || m.ExternalID != "100" || m.Author != "Ali" ||
		m.AuthorHandle != "ali" || m.CanonicalURL != "https://x.com/ali/status/100" || m.SourcePlatform != "x" ||
		m.PublishTime != time.Date(2018, 10, 10, 20, 19, 24, 0, time.UTC).Unix() {
		t.Fatalf("unexpected capture: %+v", m)
	}
	s.mu.Lock()
	body := s.contents[m.Id]
	s.mu.Unlock()
	for _, expected := range []string{
		`Full &amp; &lt;example&gt;`, `https://example.org/long`, `Continuation by the author`, `The quoted post`,
		`<img src="https://pbs.twimg.com/media/photo?format=jpg&amp;name=large"`, `src="https://pbs.twimg.com/media/poster.jpg"`,
		`href="https://video.twimg.com/high.mp4?tag=1&amp;v=2"`, `href="https://x.com/ali/status/100"`,
	} {
		if !strings.Contains(body, expected) {
			t.Errorf("missing %q in %s", expected, body)
		}
	}
	for _, unexpected := range []string{"Other person", "Short form", "t.co/photo", "invalid.mp4", "low.mp4", "<video", "<iframe"} {
		if strings.Contains(body, unexpected) {
			t.Errorf("unexpected %q in %s", unexpected, body)
		}
	}
	s.get(t, endpoint, "application/json", xThreadResponse)
	s.wait(t, 1)
}

func TestXSinglePostCanBeUpdatedFromDetail(t *testing.T) {
	s := newShell(&XPlugin{})
	endpoint := `https://twitter.com/i/api/graphql/example/TweetResultByRestId?variables=%7B%22tweetId%22%3A%22100%22%7D`
	body := `{"data":{"tweetResult":{"result":` + xFocusedPost + `}}}`
	for _, referrer := range []string{"https://twitter.com/home", "https://twitter.com/ali/status/110", "https://twitter.com/ali/status/100"} {
		req := httptest.NewRequest(http.MethodGet, endpoint, nil)
		req.Header.Set("Referer", referrer)
		s.plugin.OnRequest(req, nil)
		resp := &http.Response{Request: req, StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
		s.plugin.OnResponse(resp, nil)
		if !strings.HasSuffix(referrer, "/100") {
			s.wait(t, 0)
		}
	}
	entry := s.wait(t, 1)[0]
	s.get(t, `https://x.com/i/api/graphql/example/TweetDetail?variables=%7B%22focalTweetId%22%3A%22100%22%7D`, "application/json", xThreadResponse)
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		s.mu.Lock()
		page := s.contents[entry.Id]
		s.mu.Unlock()
		if strings.Contains(page, "Continuation by the author") {
			s.wait(t, 1)
			return
		}
	}
	t.Fatal("detail did not add the thread to the existing entry")
}
