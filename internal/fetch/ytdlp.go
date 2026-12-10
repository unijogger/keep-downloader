package fetch

// YouTube 与哔哩哔哩的视频交给 yt-dlp 下载: YouTube 网页版用 SABR 流, 直接重放地址只能拿回
// 几十字节; 两边都是音视频分轨, 要 ffmpeg 合并。yt-dlp 处理这些细节。
//
// 发布文件附带一份 yt-dlp。第一次用到时把它复制进数据目录的 bin 下, 之后每天最多检查一次更新
// (yt-dlp -U): YouTube 改版常常要求新版 yt-dlp, 附带的版本过几周就可能失效。没有附带的版本
// (比如从源代码运行) 时, 先用 PATH 上的, 再没有就从 yt-dlp 的发布页下载, 并核对发布页给出的 SHA-256。

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/unijogger/keep-downloader/internal/lang"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

const (
	ytDlpReleaseBase = "https://github.com/yt-dlp/yt-dlp/releases/latest/download/"
	ytDlpCheckEvery  = 24 * time.Hour
	ytDlpTimeout     = 30 * time.Minute
)

// ytDlpAsset 返回当前系统对应的 yt-dlp 发布文件名; 不支持的系统返回空串。
func ytDlpAsset(goos, goarch string) string {
	switch {
	case goos == "windows" && goarch == "amd64":
		return "yt-dlp.exe"
	case goos == "darwin":
		return "yt-dlp_macos"
	case goos == "linux" && goarch == "amd64":
		return "yt-dlp_linux"
	case goos == "linux" && goarch == "arm64":
		return "yt-dlp_linux_aarch64"
	}
	return ""
}

func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func binDir() (string, error) {
	d, err := sdk.DataDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(d, "bin")
	return dir, os.MkdirAll(dir, 0o750)
}

var ytDlpMu sync.Mutex

// ytDlp 返回可用的 yt-dlp 路径: 数据目录里有就用它 (每天检查一次更新); 没有就复制一份附带的
// 进去; 没有附带的就用 PATH 上的; 都没有就下载一份。
func ytDlp(ctx context.Context, progress func(string)) (string, error) {
	ytDlpMu.Lock()
	defer ytDlpMu.Unlock()

	dir, err := binDir()
	if err != nil {
		return "", err
	}
	managed := filepath.Join(dir, exeName("yt-dlp"))
	if !isFile(managed) {
		if src := bundledTool("yt-dlp"); src != "" {
			if err := copyExecutable(src, managed); err != nil {
				// 数据目录写不进去时直接用附带的, 只是不能自我更新。
				logf("yt-dlp: copy bundled %s: %v; using it in place", src, err)
				return src, nil
			}
			logf("yt-dlp: installed bundled copy from %s", src)
		}
	}
	if isFile(managed) {
		maybeUpdateYtDlp(ctx, managed)
		return managed, nil
	}
	if p, err := exec.LookPath("yt-dlp"); err == nil {
		return p, nil
	}
	if progress != nil {
		progress(lang.T("正在下载 yt-dlp", "Downloading yt-dlp"))
	}
	if err := installYtDlp(ctx, managed); err != nil {
		return "", fmt.Errorf(lang.T("下载 yt-dlp 失败: %w", "couldn't download yt-dlp: %w"), err)
	}
	return managed, nil
}

func installYtDlp(ctx context.Context, dst string) error {
	asset := ytDlpAsset(runtime.GOOS, runtime.GOARCH)
	if asset == "" {
		return fmt.Errorf(lang.T("yt-dlp 没有 %s/%s 的版本", "yt-dlp has no build for %s/%s"), runtime.GOOS, runtime.GOARCH)
	}
	client := ExternalClient(10 * time.Minute)

	sums, err := HTTPGet(ctx, client, ytDlpReleaseBase+"SHA2-256SUMS")
	if err != nil {
		return err
	}
	want := ChecksumFor(sums, asset)
	if want == "" {
		return fmt.Errorf(lang.T("发布页的 SHA2-256SUMS 里没有 %s", "SHA2-256SUMS on the release page doesn't list %s"), asset)
	}
	body, err := HTTPGet(ctx, client, ytDlpReleaseBase+asset)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(body)
	if got := hex.EncodeToString(sum[:]); got != want {
		return fmt.Errorf(lang.T("%s 校验不符: %s, 应为 %s", "%s checksum mismatch: %s, expected %s"), asset, got, want)
	}
	tmp := dst + ".download"
	if err := os.WriteFile(tmp, body, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.WriteFile(dst+".checked", nil, 0o644)
	logf("yt-dlp: installed %s", dst)
	return nil
}

// HTTPGet 取回 u 的全部内容; 状态码不是 200 时返回错误。
func HTTPGet(ctx context.Context, client *http.Client, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf(lang.T("%s: 状态码 %d", "%s: status %d"), u, resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}

// ChecksumFor 从「哈希  文件名」逐行的校验和清单里找出 name 的哈希, 找不到时返回空串。
func ChecksumFor(sums []byte, name string) string {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			return strings.ToLower(fields[0])
		}
	}
	return ""
}

// maybeUpdateYtDlp 距上次检查超过一天就运行 yt-dlp -U。更新失败不影响这次下载。
func maybeUpdateYtDlp(ctx context.Context, bin string) {
	stamp := bin + ".checked"
	if info, err := os.Stat(stamp); err == nil && time.Since(info.ModTime()) < ytDlpCheckEvery {
		return
	}
	args := []string{"-U"}
	if up := upstreamProxy(); up != "" {
		args = append(args, "--proxy", up)
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...)
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		logf("yt-dlp: update check failed: %v: %s", err, strings.TrimSpace(string(out)))
		return
	}
	_ = os.WriteFile(stamp, nil, 0o644)
	logf("yt-dlp: %s", lastNonEmptyLine(string(out)))
}

// ffmpegDir 返回能实际运行的 ffmpeg 所在目录, 供 --ffmpeg-location。ffmpeg 跑不起来时返回空,
// yt-dlp 会退回下载不需要合并的单文件格式, 画质低一些但仍能下。
func ffmpegDir() string {
	p := ffmpegPath()
	if p == "" {
		return ""
	}
	cmd := exec.Command(p, "-hide_banner", "-version")
	hideWindow(cmd)
	if err := cmd.Run(); err != nil {
		logf("yt-dlp: ffmpeg at %s does not run (%v), merging disabled", p, err)
		return ""
	}
	return filepath.Dir(p)
}

// jsRuntimeArgs 把找到的 deno 指给 yt-dlp (解 YouTube 的签名需要 JS 运行时);
// 找不到时 yt-dlp 自己在 PATH 上找。
func jsRuntimeArgs() []string {
	if p := denoPath(); p != "" {
		return []string{"--js-runtimes", "deno:" + p}
	}
	return nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// 优先 H.264 + m4a, 浏览器可以直接播放; 退而求其次取最好的 mp4 或任意最好的单文件。
const ytDlpFormat = "bv*[vcodec^=avc1]+ba[ext=m4a]/b[ext=mp4]/bv*+ba/b"

func ytDlpBaseArgs(outDir, baseName string) []string {
	return []string{
		"--no-playlist", "--no-progress", "--no-simulate",
		"--print", "after_move:filepath",
		"-f", ytDlpFormat,
		"--merge-output-format", "mp4",
		"-o", filepath.Join(outDir, baseName+".%(ext)s"),
	}
}

// subtitleArgs 是一并下载 langs 这些语言的字幕的参数; 设置里关掉字幕时为空。
// 字幕存为 .srt, 认得它的播放器最多: 平台直接给 srt 时用它, 否则有 ffmpeg 就转成 srt。
func subtitleArgs(langs string, ffmpeg bool) []string {
	if !wantSubtitles() {
		return nil
	}
	args := []string{"--write-subs", "--write-auto-subs", "--sub-langs", langs, "--sub-format", "srt/best"}
	if ffmpeg {
		args = append(args, "--convert-subs", "srt")
	}
	return args
}

// errYtdlpTimeout 表示 yt-dlp 超过 ytDlpTimeout 还没结束。
var errYtdlpTimeout error = ytdlpTimeout{}

type ytdlpTimeout struct{}

func (ytdlpTimeout) Error() string {
	return lang.T("yt-dlp 下载超时 (30 分钟)", "yt-dlp timed out (30 minutes)")
}

func runYtDlp(ctx context.Context, bin string, args []string) (stdout, stderr string, err error) {
	cctx, cancel := context.WithTimeout(ctx, ytDlpTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...)
	hideWindow(cmd)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err = cmd.Run()
	if err != nil && errors.Is(cctx.Err(), context.DeadlineExceeded) {
		err = errYtdlpTimeout
	} else if err != nil && ctx.Err() != nil {
		err = ErrCancelled
	}
	return out.String(), errb.String(), err
}

// outputPath 从 yt-dlp 的输出里取最终文件路径, 取不到时按约定的文件名找。
func outputPath(stdout, outDir, baseName string) (string, error) {
	if p := lastNonEmptyLine(stdout); p != "" && fileExists(p) {
		return p, nil
	}
	if guess := filepath.Join(outDir, baseName+".mp4"); fileExists(guess) {
		return guess, nil
	}
	return "", fmt.Errorf(lang.T("yt-dlp 已结束, 但没有找到输出文件 (输出: %q)", "yt-dlp finished, but no output file was found (output: %q)"), strings.TrimSpace(stdout))
}

// DownloadYouTube 用 yt-dlp 把 videoURL 下载为 outDir/baseName.mp4, 并尽量带上平台字幕
// (落在同一目录, 名为 baseName.<语言>.srt)。走上游代理与登录 cookie。
func DownloadYouTube(ctx context.Context, videoURL, outDir, baseName string, progress func(string)) (string, error) {
	if strings.TrimSpace(videoURL) == "" {
		return "", errors.New(lang.T("没有视频地址", "no video address"))
	}
	bin, err := ytDlp(ctx, progress)
	if err != nil {
		return "", err
	}
	args := ytDlpBaseArgs(outDir, baseName)
	if up := upstreamProxy(); up != "" {
		args = append(args, "--proxy", up)
	}
	ffmpeg := ffmpegDir()
	if ffmpeg != "" {
		args = append(args, "--ffmpeg-location", ffmpeg)
	}
	args = append(args, jsRuntimeArgs()...)
	cargs, cleanup := cookiesArgs("youtube")
	defer cleanup()
	args = append(args, cargs...)

	// 字幕每个视频最多取两条: 原生语言轨与 zh-Hans。原生语言轨在前: 被限流的多是机器翻译出的
	// zh-Hans, yt-dlp 停在它那里时, 已经存下的原生语言轨还在。字幕接口对共享出口 IP 的配额很低,
	// 多取会让 IP 被限流很久; 翻译轨的跳过参数对自动字幕不起作用, 所以不能列太多语言。
	subs := subtitleArgs(".*-orig,zh-Hans", ffmpeg != "")
	if subs != nil {
		subs = append(subs, "--sleep-subtitles", "1", "--extractor-args", "youtube:skip=translated_subs")
	}
	if progress != nil {
		progress(lang.T("yt-dlp 下载中", "yt-dlp downloading"))
	}
	logf("yt-dlp(youtube): start url=%s proxy=%v cookies=%v", videoURL, upstreamProxy() != "", cargs != nil)
	stdout, stderr, err := runYtDlp(ctx, bin, append(append(append([]string{}, args...), subs...), videoURL))
	// 字幕下载 (常见是限流) 或转换失败不应连累视频本身: 不带字幕再试一次。
	if err != nil && subs != nil && (strings.Contains(stderr, "Unable to download video subtitles") || strings.Contains(stderr, "Preprocessing:")) {
		logf("yt-dlp(youtube): subtitles failed (%s), retrying without", youtubeErrHint(stderr))
		stdout, stderr, err = runYtDlp(ctx, bin, append(append([]string{}, args...), videoURL))
	}
	if err != nil {
		if errors.Is(err, ErrCancelled) || errors.Is(err, errYtdlpTimeout) {
			return "", err
		}
		return "", fmt.Errorf(lang.T("yt-dlp 下载失败: %s", "yt-dlp download failed: %s"), youtubeErrHint(stderr))
	}
	return outputPath(stdout, outDir, baseName)
}

// DownloadBilibili 用 yt-dlp 把 videoURL (视频页地址) 下载为 outDir/baseName.mp4, 并尽量带上
// 字幕 (baseName.<语言>.srt)。国内直连, 不走上游代理; 有登录 cookie 才能下 480P 以上。
func DownloadBilibili(ctx context.Context, videoURL, outDir, baseName string, progress func(string)) (string, error) {
	if strings.TrimSpace(videoURL) == "" {
		return "", errors.New(lang.T("没有视频地址", "no video address"))
	}
	bin, err := ytDlp(ctx, progress)
	if err != nil {
		return "", err
	}
	args := ytDlpBaseArgs(outDir, baseName)
	ffmpeg := ffmpegDir()
	if ffmpeg != "" {
		args = append(args, "--ffmpeg-location", ffmpeg)
	}
	// 字幕接口要登录 cookie, 拿不到就没有字幕; 弹幕轨不匹配这些语言, 自然排除。
	args = append(args, subtitleArgs("zh.*,ai-zh,en.*", ffmpeg != "")...)
	cargs, cleanup := cookiesArgs("bilibili")
	defer cleanup()
	args = append(args, cargs...)
	args = append(args, videoURL)

	if progress != nil {
		progress(lang.T("yt-dlp 下载中", "yt-dlp downloading"))
	}
	logf("yt-dlp(bilibili): start url=%s cookies=%v", videoURL, cargs != nil)
	stdout, stderr, err := runYtDlp(ctx, bin, args)
	if err != nil {
		if errors.Is(err, ErrCancelled) || errors.Is(err, errYtdlpTimeout) {
			return "", err
		}
		return "", fmt.Errorf(lang.T("yt-dlp 下载失败: %s", "yt-dlp download failed: %s"), bilibiliErrHint(stderr))
	}
	return outputPath(stdout, outDir, baseName)
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			return t
		}
	}
	return ""
}

func lastErrorLine(stderr string) string {
	s := strings.TrimSpace(stderr)
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], "ERROR") {
			return strings.TrimSpace(lines[i])
		}
	}
	if s == "" {
		return lang.T("yt-dlp 没有输出错误信息", "yt-dlp gave no error message")
	}
	if r := []rune(s); len(r) > 300 {
		s = "…" + string(r[len(r)-300:])
	}
	return s
}

func youtubeErrHint(stderr string) string {
	if strings.Contains(stderr, "confirm you") || strings.Contains(stderr, "not a bot") {
		return lang.T("YouTube 要求验证不是机器人: 请在浏览器里登录 YouTube 后再播放一次这个视频",
			"YouTube wants to confirm you're not a bot: sign in to YouTube in the browser, then play this video again")
	}
	return lastErrorLine(stderr)
}

func bilibiliErrHint(stderr string) string {
	switch {
	case strings.Contains(stderr, "-352") || strings.Contains(stderr, "risk"):
		return lang.T("哔哩哔哩风控拦截: 请在浏览器里登录哔哩哔哩后再播放一次这个视频",
			"Bilibili blocked the request: sign in to Bilibili in the browser, then play this video again")
	case strings.Contains(stderr, "VIP") || strings.Contains(stderr, "大会员"):
		return lang.T("这个视频需要大会员: 请用开通了大会员的账号在浏览器里登录后再试",
			"This video needs a Bilibili premium membership: sign in with a premium account in the browser, then try again")
	}
	return lastErrorLine(stderr)
}
