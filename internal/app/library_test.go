package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

func callWindow(t *testing.T, a *App, method, path, body string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, "http://wails.localhost"+path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	a.WindowHandler().ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// 「已下载」列出下载过、文件也还在的内容, 不管文件在不在现在的下载位置里; 列表只有一个文件,
// 文件被删掉的项从里面去掉。
func TestLibrary(t *testing.T) {
	a := newTestApp(t)
	dir := t.TempDir()
	drive := filepath.Join(t.TempDir(), "drive")
	list := func() []savedItem {
		t.Helper()
		code, body := callWindow(t, a, http.MethodGet, "/api/library", "")
		var v libraryView
		if code != 200 || json.Unmarshal(body, &v) != nil {
			t.Fatalf("library: %d %s", code, body)
		}
		if v.Dir != a.cfg.get().SaveDir {
			t.Errorf("dir %q", v.Dir)
		}
		return v.Items
	}
	titles := func() string {
		var s []string
		for _, it := range list() {
			s = append(s, it.Title)
		}
		return strings.Join(s, " ")
	}
	if items := list(); items == nil || len(items) != 0 {
		t.Errorf("nothing downloaded yet: %+v", items)
	}

	add := func(path string, m sdk.MediaInfo) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("content"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := a.library.add(path, m); err != nil {
			t.Fatal(err)
		}
	}
	video := filepath.Join(dir, "a.mp4")
	add(video, sdk.MediaInfo{Title: "旧标题", Classify: "video"})
	add(filepath.Join(drive, "b.html"), sdk.MediaInfo{Classify: "article"})
	add(filepath.Join(dir, "c.pdf"), sdk.MediaInfo{Title: "C", Suffix: ".pdf"})
	// 同一个文件再存一次: 仍是一项, 用新的。
	add(video, sdk.MediaInfo{Title: "A", Classify: "video", Author: "作者", SourcePlatform: "bilibili", CanonicalURL: "https://example.com/a", Duration: 61})
	if got := titles(); got != "A C b" {
		t.Errorf("listed %q", got)
	}
	it := list()[0]
	if it.Kind != "video" || it.Author != "作者" || it.Source != "bilibili" || it.URL != "https://example.com/a" || it.Duration != 61 ||
		it.File != "a.mp4" || it.Size != 7 || it.Saved == 0 || list()[1].Kind != "document" {
		t.Errorf("a: %+v", it)
	}

	// 重新打开程序后照旧列出。
	a.library = newLibrary(a.library.file)
	if got := titles(); got != "A C b" {
		t.Errorf("after restart %q", got)
	}
	if p, err := a.library.path(it.ID); err != nil || p != video {
		t.Errorf("path: %q %v", p, err)
	}
	for _, id := range []string{"", "missing", "../config.json", video} {
		if p, err := a.library.path(id); err == nil {
			t.Errorf("path(%q) = %q, want an error", id, p)
		}
	}

	// 删掉的文件从列表里去掉; 整个文件夹都不在时 (移动硬盘没接上) 只是不列出, 回来后照旧。
	if err := os.Remove(video); err != nil {
		t.Fatal(err)
	}
	if code, body := callWindow(t, a, http.MethodPost, "/api/library/open", `{"id":"`+it.ID+`"}`); code != http.StatusBadRequest || !strings.Contains(string(body), "不在原来的位置") {
		t.Errorf("open a deleted file: %d %s", code, body)
	}
	if err := os.Rename(drive, drive+"-away"); err != nil {
		t.Fatal(err)
	}
	if got := titles(); got != "C" {
		t.Errorf("after deleting: %q", got)
	}
	if b, _ := os.ReadFile(a.library.file); strings.Contains(string(b), "a.mp4") || !strings.Contains(string(b), "b.html") {
		t.Errorf("list file: %s", b)
	}
	if err := os.Rename(drive+"-away", drive); err != nil {
		t.Fatal(err)
	}
	if got := titles(); got != "C b" {
		t.Errorf("drive back: %q", got)
	}
}

// 一次保存多条时, 同时只进行 maxSaves 条, 其余排队; 排队时取消的不会开始。
func TestSaveMany(t *testing.T) {
	video := bytes.Repeat([]byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p'}, 512)
	release := make(chan struct{})
	var mu sync.Mutex
	hit := map[string]bool{}
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hit[r.URL.Path] = true
		mu.Unlock()
		<-release
		http.ServeContent(w, r, "v.mp4", time.Time{}, bytes.NewReader(video))
	}))
	defer src.Close()
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	hits := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(hit)
	}

	a := newTestApp(t)
	var ids []string
	for i := 0; i < maxSaves+2; i++ {
		id := fmt.Sprintf("v%d", i)
		ids = append(ids, id)
		a.store.add(sdk.MediaInfo{Id: id, Url: src.URL + "/" + id + ".mp4", Classify: "video", Suffix: ".mp4", Title: "视频 " + id}, true)
	}
	a.store.add(sdk.MediaInfo{Id: "done", Classify: "video", Title: "已保存的"}, true)
	a.store.update("done", func(e *entry) { e.State, e.Path = "saved", "/somewhere/done.mp4" })

	body, _ := json.Marshal(map[string][]string{"ids": append(append([]string{}, ids...), "done", "missing")})
	code, out := callWindow(t, a, http.MethodPost, "/api/items/save-many", string(body))
	if code != 200 || !strings.Contains(string(out), fmt.Sprintf(`"started":%d`, len(ids))) {
		t.Fatalf("save-many: %d %s", code, out)
	}
	if e, _ := a.store.get("done"); e.State != "saved" || e.Path != "/somewhere/done.mp4" {
		t.Errorf("saved entry touched: %+v", e)
	}

	deadline := time.Now().Add(5 * time.Second)
	for hits() < maxSaves && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	if n := hits(); n != maxSaves {
		t.Fatalf("%d saves reached the server, want %d", n, maxSaves)
	}
	if n := a.ActiveSaves(); n != len(ids) {
		t.Errorf("ActiveSaves = %d, want %d (queued ones count)", n, len(ids))
	}
	for _, id := range ids[maxSaves:] {
		if e, _ := a.store.get(id); e.State != "saving" || !e.Queued {
			t.Errorf("%s: state %q queued %v", id, e.State, e.Queued)
		}
	}

	last := ids[len(ids)-1]
	a.cancelSave(last)
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if e, _ := a.store.get(last); e.State == "" && !e.Queued {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if e, _ := a.store.get(last); e.State != "" || e.Queued {
		t.Fatalf("cancelled while queued: %+v", e)
	}

	close(release)
	released = true
	for _, id := range ids[:len(ids)-1] {
		if e := waitSaved(t, a, id); e.State != "saved" || e.Queued {
			t.Errorf("%s: %+v", id, e)
		}
	}
	mu.Lock()
	if hit["/"+last+".mp4"] {
		t.Error("the cancelled save still downloaded")
	}
	mu.Unlock()

	items, err := a.library.list()
	if err != nil || len(items) != len(ids)-1 {
		t.Fatalf("library after saving: %v %+v", err, items)
	}
	for _, it := range items {
		if it.Kind != "video" || !strings.HasPrefix(it.Title, "视频 v") || it.Size != int64(len(video)) {
			t.Errorf("library item %+v", it)
		}
	}
}

// 条目的类型与界面的类型筛选同一套: 视频号的图集单列为图集, 没报类型的文档按扩展名认。
func TestContentKind(t *testing.T) {
	cases := []struct {
		m    sdk.MediaInfo
		want string
	}{
		{sdk.MediaInfo{Classify: "video"}, "video"},
		{sdk.MediaInfo{Classify: "article"}, "article"},
		{sdk.MediaInfo{Classify: "article", OtherData: map[string]string{"media_kind": "gallery"}}, "gallery"},
		{sdk.MediaInfo{Suffix: ".pdf"}, "document"},
		{sdk.MediaInfo{Suffix: ".EPUB"}, "document"},
		{sdk.MediaInfo{}, ""},
	}
	for _, c := range cases {
		if got := contentKind(c.m); got != c.want {
			t.Errorf("contentKind(%+v) = %q, want %q", c.m, got, c.want)
		}
	}
}
