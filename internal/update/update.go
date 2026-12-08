// Package update 查询本项目发布页上的最新版本, 并让插件包把自己替换成新版本。
//
// 按插件协议 (docs/plugin-protocol.md §6), 插件运行时可以改写自己的安装目录: 先写可执行文件
// 等其它文件, 最后写 plugin.json。宿主看到 plugin.json 里的版本变了, 就停掉旧进程, 从安装目录
// 启动新版本。
package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/unijogger/keep-downloader/internal/fetch"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

const (
	// Repo 是本项目的 GitHub 仓库。
	Repo = "unijogger/keep-downloader"
	// ReleasesPage 是发布页地址, 界面上的「新版本」链接指向这里。
	ReleasesPage = "https://github.com/" + Repo + "/releases"

	latestAPI = "https://api.github.com/repos/" + Repo + "/releases/latest"
	sumsName  = "SHA256SUMS"
	pluginID  = "keep-downloader"
)

// Release 是发布页上的一个版本。
type Release struct {
	Version string            // 不带前缀 v, 如 1.2.0
	Page    string            // 该版本的发布页
	Assets  map[string]string // 文件名 → 下载地址
}

// latestURL 在测试里换成本地服务。
var latestURL = latestAPI

// Latest 取发布页上的最新版本。
func Latest(ctx context.Context, client *http.Client) (*Release, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("查询最新版本: 状态码 %d", resp.StatusCode)
	}
	var body struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}
	r := &Release{Version: strings.TrimPrefix(body.TagName, "v"), Page: body.HTMLURL, Assets: map[string]string{}}
	for _, a := range body.Assets {
		r.Assets[a.Name] = a.URL
	}
	if _, ok := parseVersion(r.Version); !ok {
		return nil, fmt.Errorf("无法识别的版本号 %q", body.TagName)
	}
	return r, nil
}

// Newer 判断版本 a 是否比 b 新。任一方不是 x.y.z 形式时返回 false, 开发版因此永远不更新。
func Newer(a, b string) bool {
	va, ok1 := parseVersion(a)
	vb, ok2 := parseVersion(b)
	if !ok1 || !ok2 {
		return false
	}
	for i := range va {
		if va[i] != vb[i] {
			return va[i] > vb[i]
		}
	}
	return false
}

func parseVersion(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(strings.TrimPrefix(v, "v"), ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// PluginPackageName 是一个系统的完整插件包在发布页上的文件名: 内含该系统的插件程序与附带的
// yt-dlp、ffmpeg、deno, 供用户安装。
func PluginPackageName(version, goos, goarch string) string {
	return "keep-downloader-" + version + "-" + goos + "-" + goarch + ".proxyplugin"
}

// UpdatePackageName 是一个系统的更新文件在发布页上的文件名: 格式与插件包相同, 只是不带附带的工具。
func UpdatePackageName(version, goos, goarch string) string {
	return "keep-downloader-plugin-update-" + version + "-" + goos + "-" + goarch + ".zip"
}

// toolNames 是插件包附带的工具, 放在 bin/<系统>-<架构>/ 下。
var toolNames = []string{"yt-dlp", "ffmpeg", "deno"}

// manifest 是 plugin.json 中更新时要看的字段。
type manifest struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	// Tools 是附带工具的标识, 由 scripts/tools.sh 算出; 工具或其许可证说明变了, 标识就变。
	Tools string `json:"tools"`
}

// UpdatePlugin 在发布页有新版本时更新安装目录 home, 返回新版本号; 已是最新时返回空串。
//
// 附带的工具很少随插件一起变, 所以先下载约 4 MB 的更新文件: 它的工具标识与已安装的相同, 就只装它;
// 不同, 或者安装目录里的工具不全, 再下载一百多 MB 的完整插件包。两种文件都核对发布页的 SHA-256。
func UpdatePlugin(ctx context.Context, client *http.Client, home, current string) (string, error) {
	rel, err := Latest(ctx, client)
	if err != nil {
		return "", err
	}
	if !Newer(rel.Version, current) {
		return "", nil
	}
	sumsURL := rel.Assets[sumsName]
	if sumsURL == "" {
		return "", fmt.Errorf("版本 %s 的发布页缺少 %s", rel.Version, sumsName)
	}
	sums, err := fetch.HTTPGet(ctx, client, sumsURL)
	if err != nil {
		return "", err
	}
	download := func(name string) (string, error) {
		u := rel.Assets[name]
		if u == "" {
			return "", fmt.Errorf("版本 %s 的发布页缺少 %s", rel.Version, name)
		}
		want := fetch.ChecksumFor(sums, name)
		if want == "" {
			return "", fmt.Errorf("%s 里没有 %s", sumsName, name)
		}
		return downloadVerified(ctx, client, u, name, want)
	}

	updateName := UpdatePackageName(rel.Version, runtime.GOOS, runtime.GOARCH)
	if have := installedTools(home); have != "" && rel.Assets[updateName] != "" {
		pkg, err := download(updateName)
		if err != nil {
			return "", err
		}
		defer os.Remove(pkg)
		m, err := packageManifest(pkg)
		if err != nil {
			return "", err
		}
		if m.Tools == have {
			if err := installPackage(pkg, home, rel.Version); err != nil {
				return "", err
			}
			return rel.Version, nil
		}
	}

	pkg, err := download(PluginPackageName(rel.Version, runtime.GOOS, runtime.GOARCH))
	if err != nil {
		return "", err
	}
	defer os.Remove(pkg)
	if err := installPackage(pkg, home, rel.Version); err != nil {
		return "", err
	}
	return rel.Version, nil
}

// installedTools 返回安装目录里附带工具的标识。plugin.json 没有标识, 或本系统的工具文件不全时
// 返回空串, 这时更新要下载完整的插件包。
func installedTools(home string) string {
	b, err := os.ReadFile(filepath.Join(home, "plugin.json"))
	if err != nil {
		return ""
	}
	var m manifest
	if json.Unmarshal(b, &m) != nil || m.Tools == "" {
		return ""
	}
	dir := filepath.Join(home, "bin", runtime.GOOS+"-"+runtime.GOARCH)
	for _, name := range toolNames {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || !info.Mode().IsRegular() {
			return ""
		}
	}
	return m.Tools
}

// downloadVerified 把 u 下载成临时文件并核对 SHA-256, 返回临时文件的路径。插件包附带 yt-dlp、
// ffmpeg、deno, 有一百多 MB, 所以边下载边写盘, 不整个读进内存。
func downloadVerified(ctx context.Context, client *http.Client, u, name, want string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: 状态码 %d", u, resp.StatusCode)
	}
	dir := "" // 没有数据目录时用系统的临时目录
	if d, err := sdk.DataDir(); err == nil {
		dir = d
	}
	f, err := os.CreateTemp(dir, "update-*.proxyplugin")
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && hex.EncodeToString(h.Sum(nil)) != want {
		err = fmt.Errorf("%s 校验不符", name)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// openPackage 打开插件包, 检查全部条目, 读出 plugin.json。调用方负责关闭返回的 zr。
// 插件包里只允许 plugin.json、LICENSE、NOTICE、licenses/ 下的文件与 bin/<系统>-<架构>/ 下的文件。
func openPackage(pkg string) (zr *zip.ReadCloser, raw []byte, m manifest, files []*zip.File, err error) {
	zr, err = zip.OpenReader(pkg)
	if err != nil {
		return nil, nil, m, nil, err
	}
	fail := func(e error) (*zip.ReadCloser, []byte, manifest, []*zip.File, error) {
		zr.Close()
		return nil, nil, m, nil, e
	}
	var manifestEntry *zip.File
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := path.Clean(f.Name)
		if !allowedEntry(name) {
			return fail(fmt.Errorf("插件包里有不该出现的文件 %q", f.Name))
		}
		if name == "plugin.json" {
			manifestEntry = f
		} else {
			files = append(files, f)
		}
	}
	if manifestEntry != nil {
		if raw, err = readEntry(manifestEntry, 1<<20); err != nil {
			return fail(err)
		}
	}
	if raw == nil || json.Unmarshal(raw, &m) != nil {
		return fail(errors.New("插件包里没有有效的 plugin.json"))
	}
	return zr, raw, m, files, nil
}

// packageManifest 读出插件包的 plugin.json。
func packageManifest(pkg string) (manifest, error) {
	zr, _, m, _, err := openPackage(pkg)
	if err != nil {
		return m, err
	}
	zr.Close()
	return m, nil
}

// installPackage 把插件包写进安装目录: 先检查全部条目, 再写其它文件, plugin.json 最后写。
// 内容没变的文件不重写: 附带的工具很少随插件一起变, 而 Windows 上正在运行的程序不能被替换。
func installPackage(pkg, home, version string) error {
	zr, raw, m, files, err := openPackage(pkg)
	if err != nil {
		return err
	}
	defer zr.Close()
	if m.ID != pluginID || m.Version != version {
		return fmt.Errorf("插件包是 %s %s, 不是预期的 %s %s", m.ID, m.Version, pluginID, version)
	}
	for _, f := range files {
		name := path.Clean(f.Name)
		mode := os.FileMode(0o644)
		if strings.HasPrefix(name, "bin/") {
			mode = 0o755
		}
		dst := filepath.Join(home, filepath.FromSlash(name))
		if sameContent(dst, f) {
			continue
		}
		if err := writeEntry(dst, f, mode); err != nil {
			return err
		}
	}
	return writeReplace(filepath.Join(home, "plugin.json"), bytes.NewReader(raw), 0o644)
}

func allowedEntry(name string) bool {
	switch name {
	case "plugin.json", "LICENSE", "NOTICE":
		return true
	}
	if strings.Contains(name, `\`) {
		return false
	}
	parts := strings.Split(name, "/")
	ok := func(s string) bool { return s != "" && s != "." && s != ".." }
	switch {
	case len(parts) == 2 && parts[0] == "licenses":
		return ok(parts[1])
	case len(parts) == 3 && parts[0] == "bin":
		return ok(parts[1]) && ok(parts[2])
	}
	return false
}

func readEntry(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("%s 过大", f.Name)
	}
	return b, err
}

// sameContent 判断安装目录里的 dst 是否已与插件包里的 f 相同: 大小与 CRC-32 都一致。
// 插件包整体已核对过 SHA-256, 这里只用来跳过没变的文件。
func sameContent(dst string, f *zip.File) bool {
	info, err := os.Stat(dst)
	if err != nil || !info.Mode().IsRegular() || uint64(info.Size()) != f.UncompressedSize64 {
		return false
	}
	in, err := os.Open(dst)
	if err != nil {
		return false
	}
	defer in.Close()
	h := crc32.NewIEEE()
	if _, err := io.Copy(h, in); err != nil {
		return false
	}
	return h.Sum32() == f.CRC32
}

func writeEntry(dst string, f *zip.File, mode os.FileMode) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	return writeReplace(dst, rc, mode)
}

// writeReplace 先写临时文件再改名覆盖, 避免留下写了一半的文件。
func writeReplace(dst string, r io.Reader, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, r)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, mode)
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// checkInterval 是两次检查更新的最短间隔; 记录在数据目录的 update-checked 文件里, 重启不会让它提前。
const checkInterval = 24 * time.Hour

// RunPluginUpdater 在插件进程里定期检查更新, 直到 ctx 结束。home 为空或版本不是 x.y.z 时不检查。
func RunPluginUpdater(ctx context.Context, home, version string, logf func(string, ...any)) {
	if home == "" {
		return
	}
	if _, ok := parseVersion(version); !ok {
		return
	}
	// 启动后先等一会儿, 不和宿主启动时的其它工作抢网络。
	wait := 2 * time.Minute
	for {
		if last := lastChecked(); !last.IsZero() {
			if due := time.Until(last.Add(checkInterval)); due > wait {
				wait = due
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		markChecked()
		got, err := UpdatePlugin(ctx, fetch.ExternalClient(30*time.Minute), home, version)
		switch {
		case err != nil:
			logf("update check failed: %v", err)
		case got != "":
			logf("updated to %s; the host restarts the plugin with the new version", got)
			return
		}
		wait = checkInterval
	}
}

func stampPath() string {
	dir, err := sdk.DataDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "update-checked")
}

func lastChecked() time.Time {
	p := stampPath()
	if p == "" {
		return time.Time{}
	}
	info, err := os.Stat(p)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

func markChecked() {
	if p := stampPath(); p != "" {
		_ = os.WriteFile(p, nil, 0o644)
		now := time.Now()
		_ = os.Chtimes(p, now, now)
	}
}
