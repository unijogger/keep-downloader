package adapters

import (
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
