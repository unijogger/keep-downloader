package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// plat 是本系统在插件包里的目录名。
var plat = runtime.GOOS + "-" + runtime.GOARCH

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func makePackage(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func manifestJSON(id, version, tools string) string {
	b, _ := json.Marshal(map[string]string{"id": id, "version": version, "tools": tools})
	return string(b)
}

func sumLine(pkg []byte, name string) string {
	s := sha256.Sum256(pkg)
	return hex.EncodeToString(s[:]) + "  " + name + "\n"
}

// releaseServer 模拟发布页: latest 接口与 assets 里的各个文件。assets 里没有 SHA256SUMS 时按各文件
// 生成一份。返回每个文件被下载的次数。
func releaseServer(t *testing.T, version string, assets map[string][]byte) map[string]int {
	t.Helper()
	if _, ok := assets[sumsName]; !ok {
		var names []string
		for name := range assets {
			names = append(names, name)
		}
		sort.Strings(names)
		var sums strings.Builder
		sums.WriteString("0000  other-file\n")
		for _, name := range names {
			sums.WriteString(sumLine(assets[name], name))
		}
		assets[sumsName] = []byte(sums.String())
	}
	var mu sync.Mutex
	hits := map[string]int{}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest" {
			list := []map[string]string{}
			for name := range assets {
				list = append(list, map[string]string{"name": name, "browser_download_url": srv.URL + "/a/" + name})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v" + version, "html_url": srv.URL + "/page", "assets": list,
			})
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/a/")
		body, ok := assets[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		hits[name]++
		mu.Unlock()
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	prev := latestURL
	latestURL = srv.URL + "/latest"
	t.Cleanup(func() { latestURL = prev })
	return hits
}

func totalHits(hits map[string]int) int {
	n := 0
	for _, c := range hits {
		n += c
	}
	return n
}

func prepare(home, dataDir, current string) (string, error) {
	return PrepareNext(context.Background(), http.DefaultClient, home, dataDir, current)
}

func nextOf(dataDir string) string { return filepath.Join(dataDir, updateDirName, nextDirName) }

// writeFiles 在 dir 下写出 files (键是用 / 分隔的相对路径); bin/ 下的文件可执行。
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o644)
		if strings.HasPrefix(name, "bin/") {
			mode = 0o755
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
}

// homeFiles 是已安装 1.0.0、附带工具标识为 tools 的安装目录里的文件, 与插件包装好后的一样。
func homeFiles(tools string) map[string]string {
	files := map[string]string{
		"plugin.json":                       manifestJSON(pluginID, "1.0.0", tools),
		"LICENSE":                           "old-license",
		"NOTICE":                            "old-notice",
		"licenses/THIRD-PARTY-NOTICES.txt":  "old-notices",
		"bin/" + plat + "/" + exe("plugin"): "old-plugin",
	}
	for _, name := range toolNames {
		files["bin/"+plat+"/"+exe(name)] = "old-" + name
	}
	return files
}

// installedHome 准备一个按 homeFiles 安装好的目录。
func installedHome(t *testing.T, tools string) string {
	t.Helper()
	home := t.TempDir()
	writeFiles(t, home, homeFiles(tools))
	return home
}

func fullFiles(version, tools string) map[string]string {
	return map[string]string{
		"plugin.json":                       manifestJSON(pluginID, version, tools),
		"LICENSE":                           "license",
		"licenses/THIRD-PARTY-NOTICES.txt":  "notices",
		"bin/" + plat + "/" + exe("plugin"): "new-plugin",
		"bin/" + plat + "/" + exe("yt-dlp"): "new-yt-dlp",
		"bin/" + plat + "/" + exe("ffmpeg"): "new-ffmpeg",
		"bin/" + plat + "/" + exe("deno"):   "new-deno",
	}
}

func updateFiles(version, tools string) map[string]string {
	return map[string]string{
		"plugin.json":                       manifestJSON(pluginID, version, tools),
		"LICENSE":                           "license",
		"bin/" + plat + "/" + exe("plugin"): "new-plugin",
	}
}

// fileState 是目录里一个文件的内容、权限与修改时间。
type fileState struct {
	body  string
	mode  fs.FileMode
	mtime time.Time
}

// readTree 读出 dir 下的全部文件, 键是用 / 分隔的相对路径。
func readTree(t *testing.T, dir string) map[string]fileState {
	t.Helper()
	out := map[string]fileState{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = fileState{string(b), info.Mode(), info.ModTime()}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func bodies(tree map[string]fileState) map[string]string {
	out := map[string]string{}
	for name, f := range tree {
		out[name] = f.body
	}
	return out
}

// checkNext 确认 next/ 里恰好是 want 这些文件, bin/ 下的可执行。
func checkNext(t *testing.T, dataDir string, want map[string]string) {
	t.Helper()
	tree := readTree(t, nextOf(dataDir))
	if got := bodies(tree); !reflect.DeepEqual(got, want) {
		t.Errorf("next/:\n got %v\nwant %v", got, want)
	}
	// Windows 没有可执行位, Stat 一律报 0666。
	if runtime.GOOS == "windows" {
		return
	}
	for name, f := range tree {
		if strings.HasPrefix(name, "bin/") && f.mode.Perm()&0o100 == 0 {
			t.Errorf("%s not executable: %v", name, f.mode)
		}
	}
}

// homeUnchanged 确认安装目录与 before 完全相同: 文件、内容、权限与修改时间。
func homeUnchanged(t *testing.T, home string, before map[string]fileState) {
	t.Helper()
	if after := readTree(t, home); !reflect.DeepEqual(after, before) {
		t.Errorf("install dir changed:\n got %v\nwant %v", after, before)
	}
}

// updateEntries 返回数据目录的 update/ 下的条目名; 没有这个目录时为空。
func updateEntries(t *testing.T, dataDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dataDir, updateDirName))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// 工具标识没变时只下载更新文件: next/ 是安装目录的完整副本加上更新文件, 安装目录不动。
func TestPrepareNextWithUpdateFile(t *testing.T) {
	dataDir := t.TempDir()
	home := installedHome(t, "tools-a")
	before := readTree(t, home)
	full, update := PluginPackageName("1.1.0", runtime.GOOS, runtime.GOARCH), UpdatePackageName("1.1.0", runtime.GOOS, runtime.GOARCH)
	hits := releaseServer(t, "1.1.0", map[string][]byte{
		full:   makePackage(t, fullFiles("1.1.0", "tools-a")),
		update: makePackage(t, updateFiles("1.1.0", "tools-a")),
		PluginPackageName("1.1.0", "plan9", "mips"): []byte("other system"),
	})
	// 以前准备到一半留下的临时目录与下载的文件, 这次一并清掉。
	writeFiles(t, filepath.Join(dataDir, updateDirName), map[string]string{
		nextTmpPrefix + "123/plugin.json": "{}",
		"download-456":                    "partial",
	})

	got, err := prepare(home, dataDir, "1.0.0")
	if err != nil || got != "1.1.0" {
		t.Fatalf("PrepareNext = %q, %v", got, err)
	}
	if hits[update] != 1 || hits[full] != 0 {
		t.Errorf("downloads: update %d, full %d; want only the update file", hits[update], hits[full])
	}
	want := homeFiles("tools-a")
	for name, body := range updateFiles("1.1.0", "tools-a") {
		want[name] = body
	}
	checkNext(t, dataDir, want)
	homeUnchanged(t, home, before)
	if names := updateEntries(t, dataDir); !reflect.DeepEqual(names, []string{nextDirName}) {
		t.Errorf("update/ holds %v, want only next", names)
	}

	// next/ 已是发布页上的版本: 不再下载。
	n := totalHits(hits)
	if got, err := prepare(home, dataDir, "1.0.0"); err != nil || got != "" {
		t.Errorf("already prepared: %q, %v", got, err)
	}
	if totalHits(hits) != n {
		t.Errorf("downloaded again: %v", hits)
	}
	// 已是最新时什么也不做。
	if got, err := prepare(home, dataDir, "1.1.0"); err != nil || got != "" {
		t.Errorf("up to date: %q, %v", got, err)
	}
	homeUnchanged(t, home, before)
}

// 工具标识变了、工具不全、没有标识、没有更新文件时下载完整插件包: next/ 恰好是插件包里的文件,
// 安装目录里多出来的不带过去。
func TestPrepareNextWithFullPackage(t *testing.T) {
	for name, c := range map[string]struct {
		nothingInstalled bool   // 安装目录是空的
		installedTools   string // 已安装的 plugin.json 里的工具标识
		dropTool         bool   // 安装目录里少了一个工具
		withUpdate       bool   // 发布页有更新文件
		wantUpdateHits   int
	}{
		"tools changed":     {installedTools: "tools-a", withUpdate: true, wantUpdateHits: 1},
		"tool file missing": {installedTools: "tools-b", dropTool: true, withUpdate: true},
		"no tools id":       {installedTools: "", withUpdate: true},
		"nothing installed": {nothingInstalled: true, withUpdate: true},
		"no update file":    {installedTools: "tools-b"},
	} {
		t.Run(name, func(t *testing.T) {
			dataDir := t.TempDir()
			home := t.TempDir()
			if !c.nothingInstalled {
				home = installedHome(t, c.installedTools)
			}
			if c.dropTool {
				if err := os.Remove(filepath.Join(home, "bin", plat, exe("deno"))); err != nil {
					t.Fatal(err)
				}
			}
			before := readTree(t, home)
			full, update := PluginPackageName("1.1.0", runtime.GOOS, runtime.GOARCH), UpdatePackageName("1.1.0", runtime.GOOS, runtime.GOARCH)
			assets := map[string][]byte{full: makePackage(t, fullFiles("1.1.0", "tools-b"))}
			if c.withUpdate {
				assets[update] = makePackage(t, updateFiles("1.1.0", "tools-b"))
			}
			hits := releaseServer(t, "1.1.0", assets)

			got, err := prepare(home, dataDir, "1.0.0")
			if err != nil || got != "1.1.0" {
				t.Fatalf("PrepareNext = %q, %v", got, err)
			}
			if hits[full] != 1 || hits[update] != c.wantUpdateHits {
				t.Errorf("downloads: update %d, full %d", hits[update], hits[full])
			}
			checkNext(t, dataDir, fullFiles("1.1.0", "tools-b"))
			if got := installedTools(nextOf(dataDir)); got != "tools-b" {
				t.Errorf("installedTools(next) = %q", got)
			}
			homeUnchanged(t, home, before)
			if names := updateEntries(t, dataDir); !reflect.DeepEqual(names, []string{nextDirName}) {
				t.Errorf("update/ holds %v, want only next", names)
			}
		})
	}
}

// next/ 已是发布页上的版本时不下载; 发布页又有更新的版本时整个换掉 next/, 不与旧的合并。
func TestPrepareNextReplacesOlderNext(t *testing.T) {
	dataDir := t.TempDir()
	home := installedHome(t, "tools-a")
	writeFiles(t, nextOf(dataDir), map[string]string{
		"plugin.json": manifestJSON(pluginID, "1.1.0", "tools-a"),
		"NOTICE":      "prepared earlier",
	})
	prepared := readTree(t, nextOf(dataDir))

	hits := releaseServer(t, "1.1.0", map[string][]byte{
		PluginPackageName("1.1.0", runtime.GOOS, runtime.GOARCH): makePackage(t, fullFiles("1.1.0", "tools-a")),
		UpdatePackageName("1.1.0", runtime.GOOS, runtime.GOARCH): makePackage(t, updateFiles("1.1.0", "tools-a")),
	})
	if got, err := prepare(home, dataDir, "1.0.0"); err != nil || got != "" {
		t.Fatalf("same version: %q, %v", got, err)
	}
	if n := totalHits(hits); n != 0 {
		t.Errorf("downloaded %d files for a version already prepared: %v", n, hits)
	}
	if now := readTree(t, nextOf(dataDir)); !reflect.DeepEqual(now, prepared) {
		t.Errorf("next/ changed: %v", now)
	}

	releaseServer(t, "1.2.0", map[string][]byte{
		UpdatePackageName("1.2.0", runtime.GOOS, runtime.GOARCH): makePackage(t, updateFiles("1.2.0", "tools-a")),
	})
	if got, err := prepare(home, dataDir, "1.0.0"); err != nil || got != "1.2.0" {
		t.Fatalf("newer version: %q, %v", got, err)
	}
	want := homeFiles("tools-a")
	for name, body := range updateFiles("1.2.0", "tools-a") {
		want[name] = body
	}
	checkNext(t, dataDir, want)
}

// 校验不过的文件、不该出现的条目、别的插件或版本: 一律不装, 不留下 next/ 与临时文件, 安装目录不动。
func TestPrepareNextRejectsBadPackages(t *testing.T) {
	full := PluginPackageName("2.0.0", runtime.GOOS, runtime.GOARCH)
	good := map[string]string{"plugin.json": manifestJSON(pluginID, "2.0.0", ""), "bin/linux-amd64/plugin": "x"}
	with := func(extra map[string]string) map[string]string {
		files := map[string]string{"plugin.json": manifestJSON(pluginID, "2.0.0", "")}
		for k, v := range extra {
			files[k] = v
		}
		return files
	}
	cases := map[string]struct {
		files map[string]string
		sums  func(pkg []byte) string
	}{
		"checksum mismatch": {good, func([]byte) string { return strings.Repeat("0", 64) + "  " + full + "\n" }},
		"checksum missing":  {good, func([]byte) string { return "" }},
		"path escape":       {with(map[string]string{"../evil": "x"}), nil},
		"extra file":        {with(map[string]string{"run.sh": "x"}), nil},
		"deep path":         {with(map[string]string{"bin/a/b/c": "x"}), nil},
		"deep license":      {with(map[string]string{"licenses/a/b": "x"}), nil},
		"license escape":    {with(map[string]string{"licenses/../../evil": "x"}), nil},
		"other id":          {map[string]string{"plugin.json": manifestJSON("someone-else", "2.0.0", "")}, nil},
		"version":           {map[string]string{"plugin.json": manifestJSON(pluginID, "1.9.0", "")}, nil},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dataDir := t.TempDir()
			home := installedHome(t, "tools-a")
			before := readTree(t, home)
			pkg := makePackage(t, c.files)
			assets := map[string][]byte{full: pkg}
			if c.sums != nil {
				assets[sumsName] = []byte(c.sums(pkg))
			}
			releaseServer(t, "2.0.0", assets)
			if _, err := prepare(home, dataDir, "1.0.0"); err == nil {
				t.Fatal("bad package accepted")
			}
			if names := updateEntries(t, dataDir); len(names) != 0 {
				t.Errorf("left behind in update/: %v", names)
			}
			if _, err := os.Stat(filepath.Join(dataDir, "evil")); err == nil {
				t.Error("file written outside update/")
			}
			homeUnchanged(t, home, before)
		})
	}
}

// 已经复制了安装目录之后才失败: 删掉临时目录, 之前准备好的 next/ 原样留着。
func TestPrepareNextFailsHalfway(t *testing.T) {
	cases := map[string]struct {
		update  map[string]string // 发布页上的更新文件
		symlink bool              // 安装目录里有符号链接, 复制到一半失败
	}{
		"update file of another version": {update: updateFiles("1.9.0", "tools-a")},
		"update file of another plugin": {update: map[string]string{
			"plugin.json":                       manifestJSON("someone-else", "2.0.0", "tools-a"),
			"bin/" + plat + "/" + exe("plugin"): "new-plugin",
		}},
		"symlink in the install dir": {update: updateFiles("2.0.0", "tools-a"), symlink: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if c.symlink && runtime.GOOS == "windows" {
				t.Skip("creating symlinks needs privileges on Windows")
			}
			for _, hadNext := range []bool{false, true} {
				dataDir := t.TempDir()
				home := installedHome(t, "tools-a")
				if c.symlink {
					if err := os.Symlink("LICENSE", filepath.Join(home, "zz-link")); err != nil {
						t.Fatal(err)
					}
				}
				var prepared map[string]fileState
				if hadNext {
					writeFiles(t, nextOf(dataDir), map[string]string{"plugin.json": manifestJSON(pluginID, "1.5.0", "tools-a")})
					prepared = readTree(t, nextOf(dataDir))
				}
				before := readTree(t, home)
				releaseServer(t, "2.0.0", map[string][]byte{
					UpdatePackageName("2.0.0", runtime.GOOS, runtime.GOARCH): makePackage(t, c.update),
				})

				if got, err := prepare(home, dataDir, "1.0.0"); err == nil {
					t.Fatalf("hadNext=%v: prepared %q", hadNext, got)
				}
				names := updateEntries(t, dataDir)
				switch {
				case !hadNext && len(names) != 0:
					t.Errorf("left behind in update/: %v", names)
				case hadNext && !reflect.DeepEqual(names, []string{nextDirName}):
					t.Errorf("update/ holds %v, want only the earlier next", names)
				case hadNext && !reflect.DeepEqual(readTree(t, nextOf(dataDir)), prepared):
					t.Error("the earlier next/ was changed")
				}
				homeUnchanged(t, home, before)
			}
		})
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"1.2.0", "1.1.9", true},
		{"1.10.0", "1.9.0", true},
		{"1.0.0", "1.0.0", false},
		{"1.0.0", "1.0.1", false},
		{"v2.0.0", "1.0.0", true},
		{"1.1.0", "dev", false},
		{"1.1.0-rc1", "1.0.0", false},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}
