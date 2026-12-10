package adapters

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// 打开主页却没有解析出资料时, 日志说明停在哪一步, 收到的网页留在诊断目录里; 浏览器收到的不变。
func TestLinkedInUnparsedProfileIsDiagnosed(t *testing.T) {
	data := t.TempDir()
	sdk.SetDataDir(data)
	t.Cleanup(func() { sdk.SetDataDir("") })
	var sent []sdk.MediaInfo
	var logged []string
	b := newTestBridge(&sent)
	b.SaveContent = func(string, []byte) {}
	b.Log = func(s string) { logged = append(logged, s) }
	p := &LinkedInPlugin{}
	p.SetBridge(b)

	const page = `<!doctype html><html><body><div id="app">loading</div></body></html>`
	req := httptest.NewRequest(http.MethodGet, "https://www.linkedin.com/in/example/", nil)
	req.Header.Set("Sec-Fetch-Dest", "document")
	resp := &http.Response{Request: req, StatusCode: http.StatusOK, ContentLength: int64(len(page)),
		Header: http.Header{"Content-Type": {"text/html; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(page))}
	p.OnResponse(resp, nil)

	if got, _ := io.ReadAll(resp.Body); string(got) != page || len(sent) != 0 {
		t.Errorf("browser got %q, listed %d", got, len(sent))
	}
	if all := strings.Join(logged, "\n"); !strings.Contains(all, "status=200") || !strings.Contains(all, "没有解析出资料") || !strings.Contains(all, "main=0") {
		t.Errorf("log: %s", all)
	}
	if got, err := os.ReadFile(filepath.Join(data, "diag", linkedinDump)); err != nil || string(got) != page {
		t.Errorf("dump: %q %v", got, err)
	}
}

// 登录后的主页先列出顶部卡片, 滚动取来的栏目补进同一条; 直接打开与从站内点进都一样, 不同的人不混。
func TestLinkedInSectionsFillInTheListedProfile(t *testing.T) {
	const component = "https://www.linkedin.com/flagship-web/rsc-action/actions/component?componentId=com.linkedin.sdui.generated.profile.dsl.impl."
	read := func(name string) []byte {
		b, err := os.ReadFile("linkedinprofile/testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for name, first := range map[string]struct {
		method, url, dest, contentType, file, before, after string
	}{
		"opened directly":    {http.MethodGet, "https://www.linkedin.com/in/example/", "document", "text/html; charset=utf-8", "signed_in.html", "关于、技能 (58)", "关于、工作经历、教育经历、技能 (58)"},
		"opened from inside": {http.MethodPost, "https://www.linkedin.com/flagship-web/in/example/?skipRedirect=true", "empty", "application/octet-stream", "screen.flight", "", "工作经历、教育经历"},
	} {
		t.Run(name, func(t *testing.T) {
			var sent, updated []sdk.MediaInfo
			marks, contents := map[string]bool{}, map[string]string{}
			b := newTestBridge(&sent)
			b.MediaIsMarked = func(k string) bool { return marks[k] }
			b.MarkMedia = func(k string) { marks[k] = true }
			b.SaveContent = func(id string, data []byte) { contents[id] = string(data) }
			b.UpdateMedia = func(m sdk.MediaInfo) { updated = append(updated, m) }
			b.Log = func(string) {}
			p := &LinkedInPlugin{}
			p.SetBridge(b)

			get := func(method, url, dest, contentType string, body []byte) {
				t.Helper()
				var gz bytes.Buffer
				zw := gzip.NewWriter(&gz)
				_, _ = zw.Write(body)
				_ = zw.Close()
				req := httptest.NewRequest(method, url, nil)
				req.Header.Set("Sec-Fetch-Dest", dest)
				if !p.Matches(req.URL.Host, req.URL.Path) {
					t.Fatalf("%s is not matched", url)
				}
				if p.OnRequest(req, nil); req.Header.Get("Accept-Encoding") != "gzip" {
					t.Errorf("%s: Accept-Encoding %q", url, req.Header.Get("Accept-Encoding"))
				}
				resp := &http.Response{Request: req, StatusCode: http.StatusOK, ContentLength: -1, Body: io.NopCloser(bytes.NewReader(gz.Bytes())),
					Header: http.Header{"Content-Type": {contentType}, "Content-Encoding": {"gzip"}}}
				p.OnResponse(resp, nil)
				if got, _ := io.ReadAll(resp.Body); !bytes.Equal(got, gz.Bytes()) || resp.Header.Get("Content-Encoding") != "gzip" {
					t.Errorf("%s: the browser got something else", url)
				}
			}
			open := func() { get(first.method, first.url, first.dest, first.contentType, read(first.file)) }
			section := func(body []byte) {
				get(http.MethodPost, component+"profileCardsExperienceOnly", "empty", "application/octet-stream", body)
			}

			open()
			if len(sent) != 1 || sent[0].Title != "示例用户" || sent[0].OtherData[otherKeySections] != first.before {
				t.Fatalf("listed %+v", sent)
			}
			id := sent[0].Id
			section(bytes.ReplaceAll(read("section.flight"), []byte("EXAMPLE1"), []byte("EXAMPLE2"))) // 别人的栏目
			get(http.MethodPost, component+"profileCardsActivity", "empty", "application/octet-stream", []byte("0:null\n"))
			if len(updated) != 0 {
				t.Errorf("updated by someone else's section: %+v", updated)
			}
			section(read("section.flight"))
			if len(updated) != 1 || updated[0].Id != id || updated[0].OtherData[otherKeySections] != first.after || !strings.Contains(contents[id], "高级工程师") {
				t.Fatalf("updated %+v\n%s", updated, contents[id])
			}
			section(read("section.flight"))
			open() // 再打开一次, 已经读到的还在, 也不多列一条
			if len(sent) != 1 || len(updated) != 1 || !strings.Contains(contents[id], "高级工程师") {
				t.Errorf("opened again: %d listed, %d updated", len(sent), len(updated))
			}
			clear(marks) // 清空列表后再打开, 重新列出, 带着读到过的栏目
			open()
			if len(sent) != 2 || sent[1].Id == id || sent[1].OtherData[otherKeySections] != first.after || !strings.Contains(contents[sent[1].Id], "高级工程师") {
				t.Errorf("after clearing: %+v", sent)
			}
		})
	}
}
