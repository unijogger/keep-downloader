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

// 「已保存」只列出本程序写的记录, 而且记录的文件还在; 较早保存的记录没写类型, 按扩展名判断。
func TestLibrary(t *testing.T) {
	a := newTestApp(t)
	dir := a.cfg.get().SaveDir
	if err := os.MkdirAll(filepath.Join(dir, "b_files"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	older := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC).Format(time.RFC3339)
	newer := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC).Format(time.RFC3339)
	write("a.mp4", "video-bytes")
	write("a.json", `{"title":"视频 A","kind":"video","author":"作者","source":"bilibili","url":"https://example.com/a","duration":61,"saved":"`+older+`","file":"a.mp4"}`)
	write("b.html", "<html></html>")
	write("b.json", `{"title":"","saved":"`+newer+`","file":"b.html"}`)
	write("gone.json", `{"title":"文件被删了","saved":"`+newer+`","file":"gone.mp4"}`)
	write("settings.json", `{"theme":"dark"}`)
	write("escape.json", `{"title":"x","saved":"`+newer+`","file":"../a.mp4"}`)
	write("folder.json", `{"title":"x","saved":"`+newer+`","file":"b_files"}`)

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
	items := list()
	if len(items) != 2 {
		t.Fatalf("items: %+v", items)
	}
	b, av := items[0], items[1]
	if b.ID != "b.json" || b.Kind != "article" || b.Title != "b" || b.Size != int64(len("<html></html>")) {
		t.Errorf("b: %+v", b)
	}
	if av.ID != "a.json" || av.Kind != "video" || av.Title != "视频 A" || av.Author != "作者" || av.Source != "bilibili" ||
		av.Duration != 61 || av.File != "a.mp4" || av.Saved != time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC).UnixMilli() {
		t.Errorf("a: %+v", av)
	}

	// 记录改了就重新读。
	write("a.json", `{"title":"改过的标题","kind":"video","saved":"`+older+`","file":"a.mp4"}`)
	if items := list(); len(items) != 2 || items[1].Title != "改过的标题" {
		t.Errorf("after edit: %+v", items)
	}

	if p, err := a.savedPath("a.json"); err != nil || p != filepath.Join(dir, "a.mp4") {
		t.Errorf("savedPath: %q %v", p, err)
	}
	for _, id := range []string{"../a.json", "a.mp4", "escape.json", "folder.json", "settings.json", "missing.json", ""} {
		if p, err := a.savedPath(id); err == nil {
			t.Errorf("savedPath(%q) = %q, want an error", id, p)
		}
	}
	if code, body := callWindow(t, a, http.MethodPost, "/api/library/open", `{"id":"gone.json"}`); code != http.StatusBadRequest || !strings.Contains(string(body), "不在原来的位置") {
		t.Errorf("open a deleted file: %d %s", code, body)
	}

	// 存储位置还不存在时是空列表, 不是错误。
	if err := a.cfg.update(func(c *Config) { c.SaveDir = filepath.Join(dir, "not-yet") }); err != nil {
		t.Fatal(err)
	}
	if items := list(); items == nil || len(items) != 0 {
		t.Errorf("missing folder: %+v", items)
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

	items, err := a.library.list(a.cfg.get().SaveDir)
	if err != nil || len(items) != len(ids)-1 {
		t.Fatalf("library after saving: %v %+v", err, items)
	}
	for _, it := range items {
		if it.Kind != "video" || !strings.HasPrefix(it.Title, "视频 v") {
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
