package fetch

// 通用下载器: 先探测大小与是否支持分段, 能分段就多段并发, 出错则退回单段重下。
// 改编自 res-downloader 的 downloader.go (Apache-2.0)。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/unijogger/keep-downloader/internal/lang"
)

const (
	maxRetries  = 3
	retryDelay  = 3 * time.Second
	minPartSize = 1 << 20 // 每段至少 1 MiB
	defaultUA   = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/129.0.0.0 Safari/537.36"
)

// ErrCancelled 表示下载被调用方取消。
var ErrCancelled = errors.New("download cancelled")

// Options 是一次通用下载的参数。
type Options struct {
	// Headers 是要重放的请求头, 通常取自播放时浏览器发出的请求; 与连接相关的头会被过滤掉,
	// 设置了请求头名单 (Env.UseHeaders) 时只发名单里的。
	Headers map[string]string
	// Proxy 为 nil 时直连。调用方一般用 ProxyFor 决定。
	Proxy *url.URL
	// Tasks 是并发段数, <=0 时取设置里的分段数 (Env.Segments), 没有设置时取 4。
	Tasks int
	// Progress 报告已下载字节数与总字节数 (总数未知时为 -1)。
	Progress func(done, total int64)
}

// HeadersFromOtherData 解出 OtherData["headers"] 里记录的请求头, 去掉由下载器自己管理的 Range。
func HeadersFromOtherData(raw string) map[string]string {
	out := map[string]string{}
	if raw == "" {
		return out
	}
	var multi map[string][]string
	if err := json.Unmarshal([]byte(raw), &multi); err != nil {
		return out
	}
	for k, v := range multi {
		if len(v) == 0 || strings.EqualFold(k, "Range") {
			continue
		}
		out[k] = v[0]
	}
	return out
}

// 这些请求头描述的是浏览器那次连接本身, 重放会让源站拒绝或返回意外内容。
var skippedHeaders = map[string]struct{}{
	"accept-encoding": {}, "content-length": {}, "host": {}, "connection": {}, "keep-alive": {},
	"proxy-connection": {}, "transfer-encoding": {},
	"sec-fetch-site": {}, "sec-fetch-mode": {}, "sec-fetch-dest": {}, "sec-fetch-user": {},
	"sec-ch-ua": {}, "sec-ch-ua-mobile": {}, "sec-ch-ua-platform": {},
	"if-none-match": {}, "if-modified-since": {},
	"x-forwarded-for": {}, "x-real-ip": {},
}

// Download 把 rawURL 下载到 path; path 已存在时改名为「名称(1).扩展名」。返回实际写入的路径。
// 出错时删除写了一半的文件。
func Download(ctx context.Context, rawURL, path string, opt Options) (string, error) {
	d := &downloader{url: rawURL, path: path, opt: opt, headers: map[string]string{}, allow: headerAllowList(), ua: userAgent()}
	for k, v := range opt.Headers {
		if _, skip := skippedHeaders[strings.ToLower(k)]; !skip {
			d.headers[k] = v
		}
	}
	err := d.run(ctx)
	if err != nil && d.file != nil {
		_ = os.Remove(d.path)
	}
	return d.path, err
}

type part struct {
	start, end int64 // end 为 -1 表示到文件末尾
	done       int64
	completed  bool
}

type downloader struct {
	url       string
	path      string
	opt       Options
	headers   map[string]string
	allow     map[string]bool // 请求头名单, nil 表示不限
	ua        string          // 请求头里没有浏览器标识时用的 User-Agent
	client    *http.Client
	file      *os.File
	total     int64
	multipart bool
	parts     []*part
}

func (d *downloader) run(ctx context.Context) error {
	transport := &http.Transport{MaxIdleConnsPerHost: 100, IdleConnTimeout: 90 * time.Second}
	if d.opt.Proxy != nil {
		transport.Proxy = http.ProxyURL(d.opt.Proxy)
	}
	d.client = &http.Client{Transport: transport}

	if err := d.probe(ctx); err != nil {
		return err
	}
	if err := d.open(); err != nil {
		return err
	}
	defer d.file.Close()

	d.split()
	err := d.fetchParts(ctx)
	if err != nil && d.multipart && !errors.Is(err, ErrCancelled) {
		logf("download: multipart failed (%v), retrying as a single stream", err)
		d.multipart = false
		d.split()
		err = d.fetchParts(ctx)
	}
	return err
}

func (d *downloader) newRequest(ctx context.Context, method string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, d.url, nil)
	if err != nil {
		return nil, err
	}
	if _, ok := d.headers["User-Agent"]; !ok {
		req.Header.Set("User-Agent", d.ua)
	}
	if _, ok := d.headers["Referer"]; !ok {
		if u, err := url.Parse(d.url); err == nil && u.Scheme != "" && u.Host != "" {
			req.Header.Set("Referer", u.Scheme+"://"+u.Host+"/")
		}
	}
	for k, v := range d.headers {
		req.Header.Set(k, v)
	}
	// 有请求头名单时只发名单里的, 上面补的 User-Agent 与 Referer 也一样。名单里没有 User-Agent
	// 时连 Go 自带的也不发 (值为空的 User-Agent 头不会写出)。
	if d.allow != nil {
		for k := range req.Header {
			if !d.allow[http.CanonicalHeaderKey(k)] {
				req.Header.Del(k)
			}
		}
		if !d.allow["User-Agent"] {
			req.Header["User-Agent"] = []string{""}
		}
	}
	return req, nil
}

// probe 取文件大小并判断能否分段: 先发 HEAD, 不行再发只要第一个字节的 GET。
func (d *downloader) probe(ctx context.Context) error {
	var lastErr error
	for attempt := 0; attempt < maxRetries; attempt++ {
		if attempt > 0 {
			if err := sleep(ctx, retryDelay); err != nil {
				return err
			}
		}
		req, err := d.newRequest(ctx, http.MethodHead)
		if err != nil {
			return err
		}
		resp, err := d.client.Do(req)
		if err == nil && resp.StatusCode == http.StatusOK {
			resp.Body.Close()
			d.total = resp.ContentLength
			d.multipart = d.total > minPartSize && resp.Header.Get("Accept-Ranges") == "bytes"
			if d.total <= 0 {
				d.total = -1
			}
			return nil
		}
		if resp != nil {
			resp.Body.Close()
		}

		req, err = d.newRequest(ctx, http.MethodGet)
		if err != nil {
			return err
		}
		req.Header.Set("Range", "bytes=0-0")
		resp, err = d.client.Do(req)
		if err == nil && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent) {
			resp.Body.Close()
			d.total = -1
			if resp.StatusCode == http.StatusPartialContent {
				if parts := strings.Split(resp.Header.Get("Content-Range"), "/"); len(parts) > 1 {
					if n, perr := strconv.ParseInt(parts[1], 10, 64); perr == nil {
						d.total = n
					}
				}
			}
			d.multipart = false
			return nil
		}
		if resp != nil {
			resp.Body.Close()
			lastErr = fmt.Errorf("unexpected status %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		if ctx.Err() != nil {
			return ErrCancelled
		}
		logf("download: probe failed (%d/%d): %v", attempt+1, maxRetries, lastErr)
	}
	return fmt.Errorf(lang.T("获取文件信息失败: %w", "couldn't get file information: %w"), lastErr)
}

func (d *downloader) open() error {
	if err := os.MkdirAll(filepath.Dir(d.path), 0o755); err != nil {
		return err
	}
	d.path = uniquePath(d.path)
	f, err := os.OpenFile(d.path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	d.file = f
	return nil
}

func (d *downloader) split() {
	_ = d.file.Truncate(0)
	if d.total > 0 {
		_ = d.file.Truncate(d.total)
	}
	d.parts = nil
	if !d.multipart {
		end := int64(-1)
		if d.total > 0 {
			end = d.total - 1
		}
		d.parts = []*part{{start: 0, end: end}}
		return
	}
	n := d.opt.Tasks
	if n <= 0 {
		n = segments()
	}
	if d.total/int64(n) < minPartSize {
		n = int(d.total / minPartSize)
		if n < 1 {
			n = 1
		}
	}
	each := d.total / int64(n)
	for i := 0; i < n; i++ {
		start, end := each*int64(i), each*int64(i+1)-1
		if i == n-1 {
			end = d.total - 1
		}
		d.parts = append(d.parts, &part{start: start, end: end})
	}
}

func (d *downloader) fetchParts(ctx context.Context) error {
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		done    int64
		firstEr error
	)
	// 在锁内回调: 各段并发下载, 回调方看到的进度仍是依次递增的。
	report := func(n int64) {
		mu.Lock()
		defer mu.Unlock()
		done += n
		if d.opt.Progress != nil {
			d.opt.Progress(done, d.total)
		}
	}
	for _, p := range d.parts {
		wg.Add(1)
		go func(p *part) {
			defer wg.Done()
			if err := d.fetchPartWithRetry(ctx, p, report); err != nil {
				mu.Lock()
				if firstEr == nil {
					firstEr = err
				}
				mu.Unlock()
			}
		}(p)
	}
	wg.Wait()
	return firstEr
}

func (d *downloader) fetchPartWithRetry(ctx context.Context, p *part, report func(int64)) error {
	var err error
	for attempt := 0; attempt < maxRetries; attempt++ {
		if attempt > 0 {
			if serr := sleep(ctx, retryDelay); serr != nil {
				return serr
			}
		}
		err = d.fetchPart(ctx, p, report)
		if err == nil {
			p.completed = true
			return nil
		}
		if errors.Is(err, ErrCancelled) {
			return err
		}
		logf("download: part %d-%d failed (%d/%d): %v", p.start, p.end, attempt+1, maxRetries, err)
	}
	return err
}

func (d *downloader) fetchPart(ctx context.Context, p *part, report func(int64)) error {
	req, err := d.newRequest(ctx, http.MethodGet)
	if err != nil {
		return err
	}
	if d.multipart {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", p.start+p.done, p.end))
	} else if p.done > 0 {
		// 单段续传不可靠 (源站未必支持 Range), 从头再来。
		p.done = 0
	}
	resp, err := d.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ErrCancelled
		}
		return err
	}
	defer resp.Body.Close()
	if d.multipart && resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf(lang.T("源站不支持分段下载, 状态码 %d", "the site doesn't support ranged downloads, status %d"), resp.StatusCode)
	}
	if !d.multipart && resp.StatusCode != http.StatusOK {
		return fmt.Errorf(lang.T("状态码 %d", "status %d"), resp.StatusCode)
	}

	buf := make([]byte, 32*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := d.file.WriteAt(buf[:n], p.start+p.done); werr != nil {
				return werr
			}
			p.done += int64(n)
			report(int64(n))
			if p.end >= 0 && p.start+p.done > p.end {
				return nil
			}
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			if ctx.Err() != nil {
				return ErrCancelled
			}
			return rerr
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ErrCancelled
	case <-time.After(d):
		return nil
	}
}

// uniquePath 在 path 已存在时返回「名称(1).扩展名」「名称(2).扩展名」…中第一个不存在的。
func uniquePath(path string) string {
	if _, err := os.Stat(path); err != nil {
		return path
	}
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	for i := 1; ; i++ {
		p := fmt.Sprintf("%s(%d)%s", base, i, ext)
		if _, err := os.Stat(p); err != nil {
			return p
		}
	}
}

// CheckMediaFile 判断下载回来的是不是媒体本身: 过小的文件 (被拦截的占位或空响应) 与网页
// (登录页、地区限制页、防盗链页) 都算失败, 并删掉该文件。
func CheckMediaFile(path, classify string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Size() < 1024 {
		_ = os.Remove(path)
		return fmt.Errorf(lang.T("下载文件过小 (%d 字节), 可能被拦截或需要登录", "the downloaded file is too small (%d bytes); it may have been blocked or need a login"), info.Size())
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	head := make([]byte, 512)
	n, _ := f.Read(head)
	f.Close()
	if strings.HasPrefix(http.DetectContentType(head[:n]), "text/html") {
		_ = os.Remove(path)
		return fmt.Errorf(lang.T("源站返回的是网页而不是%s, 可能有地区限制、需要登录或防盗链",
			"the site returned a web page instead of the %s; it may be region-locked, need a login or block direct links"), classify)
	}
	return nil
}
