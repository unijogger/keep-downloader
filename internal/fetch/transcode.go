package fetch

// 视频转码: 微信视频号等来源常用 HEVC (H.265), 很多播放器和浏览器内核不带它的解码器。
// 打开了「HEVC 转 H.264」时, 独立程序保存视频后用 ffmpeg 看一眼编码, 不是浏览器普遍能播的
// H.264、VP8、VP9 就用 libx264 原地转码。ffmpeg 不可用或认不出编码时跳过, 原文件不动。

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/unijogger/keep-downloader/internal/lang"
)

// playableCodecs 是不用转码的视频编码, 名称按 ffmpeg 的写法。
var playableCodecs = map[string]bool{"h264": true, "vp8": true, "vp9": true}

// transcodeContainers 是转码时保留原扩展名的容器: 它们都能装 H.264。webm 只能装 VP8/VP9/AV1,
// 转成 H.264 就得换扩展名, 不在这里处理。
var transcodeContainers = map[string]bool{".mp4": true, ".m4v": true, ".mov": true, ".mkv": true}

// videoStreamRe 取 ffmpeg -i 输出里第一条视频流的编码, 如
// "Stream #0:0[0x1](und): Video: hevc (Main) (hev1 / 0x31766568), yuv420p(tv, bt709), ..."。
var videoStreamRe = regexp.MustCompile(`Stream #\d+:\d+.*?: Video: (\w+)`)

// videoCodec 用 ffmpeg 读出 path 第一条视频流的编码 (小写), 读不出时返回空串。
func videoCodec(ctx context.Context, ffmpeg, path string) string {
	cctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	// 只给输入不给输出, ffmpeg 打印流信息后以非零状态退出, 这里只看它的输出。
	cmd := exec.CommandContext(cctx, ffmpeg, "-hide_banner", "-i", path)
	hideWindow(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	_ = cmd.Run()
	m := videoStreamRe.FindStringSubmatch(stderr.String())
	if m == nil {
		return ""
	}
	return strings.ToLower(m[1])
}

// TranscodeToH264 在 path 的视频编码不是 H.264、VP8、VP9 时把它原地转成 H.264, 返回是否转了码。
// ffmpeg 不可用、认不出编码或容器不合适时跳过并记日志, 返回 false 与 nil。转码失败时原文件不动。
// 转码中取消时删掉原文件: 这次保存被取消了, 不留下没有记录的文件。
func TranscodeToH264(ctx context.Context, path string, progress func(string)) (bool, error) {
	ext := strings.ToLower(filepath.Ext(path))
	if !transcodeContainers[ext] {
		logf("transcode: skip %s: container %q", filepath.Base(path), ext)
		return false, nil
	}
	ffmpeg := ffmpegPath()
	if ffmpeg == "" {
		logf("transcode: skip %s: ffmpeg not found", filepath.Base(path))
		return false, nil
	}
	codec := videoCodec(ctx, ffmpeg, path)
	if ctx.Err() != nil {
		return false, ErrCancelled
	}
	switch {
	case codec == "":
		logf("transcode: skip %s: no video stream found (or %s does not run)", filepath.Base(path), ffmpeg)
		return false, nil
	case playableCodecs[codec]:
		return false, nil
	}
	if progress != nil {
		progress(lang.T("转码中", "Transcoding"))
	}
	logf("transcode: %s %s -> h264", filepath.Base(path), codec)

	// 临时文件保留原扩展名, ffmpeg 按它选择容器。
	tmp := strings.TrimSuffix(path, filepath.Ext(path)) + ".transcoding" + filepath.Ext(path)
	_ = os.Remove(tmp)
	args := []string{"-y", "-hide_banner", "-loglevel", "error", "-i", path,
		"-c:v", "libx264", "-preset", "fast", "-crf", "23",
		// 10 位的 HEVC 转出来会是 High 10, 大多数播放器同样播不了, 统一成 8 位。
		"-pix_fmt", "yuv420p",
		"-c:a", "copy"}
	if ext != ".mkv" {
		args = append(args, "-movflags", "+faststart") // 索引放在文件开头, 边下边播
	}
	cmd := exec.CommandContext(ctx, ffmpeg, append(args, tmp)...)
	hideWindow(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		_ = os.Remove(tmp)
		_ = os.Remove(path)
		return false, ErrCancelled
	}
	if err == nil {
		if info, serr := os.Stat(tmp); serr != nil || info.Size() == 0 {
			err = errors.New("empty output")
		}
	}
	if err != nil {
		_ = os.Remove(tmp)
		return false, fmt.Errorf(lang.T("转码失败, 保留了原文件: %v %s", "transcoding failed, the original file was kept: %v %s"),
			err, strings.TrimSpace(stderr.String()))
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	return true, nil
}
