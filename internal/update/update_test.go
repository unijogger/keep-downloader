package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/unijogger/keep-downloader/internal/sdk"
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

// useDataDir 让下载的临时文件落在测试目录里, 返回该目录。
func useDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	sdk.SetDataDir(dir)
	t.Cleanup(func() { sdk.SetDataDir("") })
	return dir
}

// installedHome 准备一个已安装 1.0.0、带附带工具 (标识为 tools) 的安装目录。
func installedHome(t *testing.T, tools string) string {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "plugin.json"), []byte(manifestJSON(pluginID, "1.0.0", tools)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "bin", plat), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range toolNames {
		if err := os.WriteFile(filepath.Join(home, "bin", plat, exe(name)), []byte("old-"+name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func fullPackage(t *testing.T, version, tools string) []byte {
	return makePackage(t, map[string]string{
		"plugin.json":                       manifestJSON(pluginID, version, tools),
		"LICENSE":                           "license",
		"licenses/THIRD-PARTY-NOTICES.txt":  "notices",
		"bin/" + plat + "/" + exe("plugin"): "new-plugin",
		"bin/" + plat + "/" + exe("yt-dlp"): "new-yt-dlp",
		"bin/" + plat + "/" + exe("ffmpeg"): "new-ffmpeg",
		"bin/" + plat + "/" + exe("deno"):   "new-deno",
	})
}

func updatePackage(t *testing.T, version, tools string) []byte {
	return makePackage(t, map[string]string{
		"plugin.json":                       manifestJSON(pluginID, version, tools),
		"LICENSE":                           "license",
		"bin/" + plat + "/" + exe("plugin"): "new-plugin",
	})
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUpdateUsesSmallFileWhenToolsUnchanged(t *testing.T) {
	dataDir := useDataDir(t)
	home := installedHome(t, "tools-a")
	full, update := PluginPackageName("1.1.0", runtime.GOOS, runtime.GOARCH), UpdatePackageName("1.1.0", runtime.GOOS, runtime.GOARCH)
	hits := releaseServer(t, "1.1.0", map[string][]byte{
		full:   fullPackage(t, "1.1.0", "tools-a"),
		update: updatePackage(t, "1.1.0", "tools-a"),
		PluginPackageName("1.1.0", "plan9", "mips"): []byte("other system"),
	})

	got, err := UpdatePlugin(context.Background(), http.DefaultClient, home, "1.0.0")
	if err != nil || got != "1.1.0" {
		t.Fatalf("UpdatePlugin = %q, %v", got, err)
	}
	if hits[update] != 1 || hits[full] != 0 {
		t.Errorf("downloads: update %d, full %d; want only the update file", hits[update], hits[full])
	}
	if s := readFile(t, filepath.Join(home, "plugin.json")); !strings.Contains(s, `"1.1.0"`) {
		t.Errorf("plugin.json not replaced: %s", s)
	}
	if s := readFile(t, filepath.Join(home, "bin", plat, exe("plugin"))); s != "new-plugin" {
		t.Errorf("plugin = %q", s)
	}
	if s := readFile(t, filepath.Join(home, "bin", plat, exe("ffmpeg"))); s != "old-ffmpeg" {
		t.Errorf("tools touched by the small update: ffmpeg = %q", s)
	}
	if left, _ := filepath.Glob(filepath.Join(dataDir, "update-*")); len(left) != 0 {
		t.Errorf("downloaded package left behind: %v", left)
	}
	// 已是最新时什么也不做。
	if got, err := UpdatePlugin(context.Background(), http.DefaultClient, home, "1.1.0"); err != nil || got != "" {
		t.Errorf("up to date: %q, %v", got, err)
	}
}

func TestUpdateFetchesFullPackage(t *testing.T) {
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
			useDataDir(t)
			home := t.TempDir()
			if !c.nothingInstalled {
				home = installedHome(t, c.installedTools)
			}
			if c.dropTool {
				if err := os.Remove(filepath.Join(home, "bin", plat, exe("deno"))); err != nil {
					t.Fatal(err)
				}
			}
			full, update := PluginPackageName("1.1.0", runtime.GOOS, runtime.GOARCH), UpdatePackageName("1.1.0", runtime.GOOS, runtime.GOARCH)
			assets := map[string][]byte{full: fullPackage(t, "1.1.0", "tools-b")}
			if c.withUpdate {
				assets[update] = updatePackage(t, "1.1.0", "tools-b")
			}
			hits := releaseServer(t, "1.1.0", assets)

			got, err := UpdatePlugin(context.Background(), http.DefaultClient, home, "1.0.0")
			if err != nil || got != "1.1.0" {
				t.Fatalf("UpdatePlugin = %q, %v", got, err)
			}
			if hits[full] != 1 || hits[update] != c.wantUpdateHits {
				t.Errorf("downloads: update %d, full %d", hits[update], hits[full])
			}
			for _, tool := range toolNames {
				if s := readFile(t, filepath.Join(home, "bin", plat, exe(tool))); s != "new-"+tool {
					t.Errorf("%s = %q", tool, s)
				}
			}
			if s := readFile(t, filepath.Join(home, "licenses", "THIRD-PARTY-NOTICES.txt")); s != "notices" {
				t.Errorf("notices = %q", s)
			}
			if got := installedTools(home); got != "tools-b" {
				t.Errorf("installedTools after update = %q", got)
			}
			info, err := os.Stat(filepath.Join(home, "bin", plat, exe("yt-dlp")))
			// Windows 没有可执行位, Stat 一律报 0666。
			if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0o100 == 0) {
				t.Errorf("tool not executable: %v, %v", info, err)
			}
		})
	}
}

func TestInstallSkipsUnchangedFiles(t *testing.T) {
	useDataDir(t)
	home := installedHome(t, "tools-a")
	tool := filepath.Join(home, "bin", plat, exe("ffmpeg"))
	before, err := os.Stat(tool)
	if err != nil {
		t.Fatal(err)
	}
	pkg := makePackage(t, map[string]string{
		"plugin.json":                       manifestJSON(pluginID, "1.1.0", "tools-b"),
		"bin/" + plat + "/" + exe("ffmpeg"): "old-ffmpeg",
		"bin/" + plat + "/" + exe("yt-dlp"): "new-yt-dlp",
	})
	releaseServer(t, "1.1.0", map[string][]byte{PluginPackageName("1.1.0", runtime.GOOS, runtime.GOARCH): pkg})

	if _, err := UpdatePlugin(context.Background(), http.DefaultClient, home, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(tool); err != nil || !os.SameFile(before, after) {
		t.Errorf("unchanged ffmpeg was rewritten (err %v)", err)
	}
	if s := readFile(t, filepath.Join(home, "bin", plat, exe("yt-dlp"))); s != "new-yt-dlp" {
		t.Errorf("yt-dlp = %q", s)
	}
}

func TestUpdatePluginRejectsBadPackages(t *testing.T) {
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
			useDataDir(t)
			home := t.TempDir()
			pkg := makePackage(t, c.files)
			assets := map[string][]byte{full: pkg}
			if c.sums != nil {
				assets[sumsName] = []byte(c.sums(pkg))
			}
			releaseServer(t, "2.0.0", assets)
			if _, err := UpdatePlugin(context.Background(), http.DefaultClient, home, "1.0.0"); err == nil {
				t.Fatal("bad package accepted")
			}
			if _, err := os.Stat(filepath.Join(home, "plugin.json")); err == nil {
				t.Error("plugin.json written for a rejected package")
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(home), "evil")); err == nil {
				t.Error("file written outside the install dir")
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
