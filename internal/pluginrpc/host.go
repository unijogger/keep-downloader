package pluginrpc

import (
	"bytes"
	"errors"
	"io"
	"log"
	"net/rpc"
	"strconv"
	"strings"
	"sync"

	"github.com/unijogger/keep-downloader/internal/fetch"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

// host 是到宿主 Host.* 方法的客户端。宿主连上 host 角色的连接之前, 调用会等待。
type host struct {
	ready  chan struct{}
	once   sync.Once
	client *rpc.Client
}

func newHost() *host { return &host{ready: make(chan struct{})} }

func (h *host) attach(c *rpc.Client) {
	h.once.Do(func() {
		h.client = c
		close(h.ready)
	})
}

func (h *host) call(method string, args, reply interface{}) error {
	<-h.ready
	if reply == nil {
		reply = &struct{}{}
	}
	err := h.client.Call("Host."+method, args, reply)
	if err != nil && !errors.Is(err, rpc.ErrShutdown) {
		log.Printf("Host.%s: %v", method, err)
	}
	return err
}

// readBody 向宿主取一次调用里的请求体或响应体。
func (h *host) readBody(callID, part string) ([]byte, error) {
	var r hostReadBodyReply
	if err := h.call("ReadBody", hostReadBodyArgs{CallID: callID, Part: part}, &r); err != nil {
		return nil, err
	}
	return r.Data, nil
}

func (h *host) config(key string) interface{} {
	var r hostConfigReply
	if h.call("GetConfig", hostKeyArgs{Key: key}, &r) != nil {
		return nil
	}
	return r.Value
}

func (h *host) configString(key string) string {
	s, _ := h.config(key).(string)
	return s
}

func (h *host) configBool(key string) bool {
	b, _ := h.config(key).(bool)
	return b
}

// configInt 取数值设置。JSON 的数字解出来是 float64; 宿主写成字符串的也认。取不到时为 0。
func (h *host) configInt(key string) int {
	switch v := h.config(key).(type) {
	case float64:
		return int(v)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		return n
	}
	return 0
}

// bridge 为一个适配器生成 Bridge, 各函数转成对宿主的调用。
func (h *host) bridge(info sdk.Info) *sdk.Bridge {
	send := func(event string, data any) { _ = h.call("Send", hostSendArgs{Type: event, Data: data}, nil) }
	return &sdk.Bridge{
		Report:       func(m sdk.MediaInfo) { send("newResources", sdk.Complete(m, info)) },
		ReportViewed: func(m sdk.MediaInfo) { send("galleryViewed", sdk.Complete(m, info)) },
		MarkPlayed:   func(mediaURL string) { send("videoPlayed", map[string]string{"Url": mediaURL}) },
		UpdateMedia:  func(sdk.MediaInfo) {}, // 协议里没有这一项

		MediaIsMarked: func(key string) bool {
			var r hostMarkedReply
			_ = h.call("MediaIsMarked", hostKeyArgs{Key: key}, &r)
			return r.Marked
		},
		MarkMedia: func(key string) { _ = h.call("MarkMedia", hostKeyArgs{Key: key}, nil) },
		SaveContent: func(id string, data []byte) {
			_ = h.call("SaveContent", hostSaveContentArgs{ID: id, Data: data}, nil)
		},
		GetContent: func(id string) ([]byte, bool) {
			var r hostGetContentReply
			if h.call("GetContent", hostIDArgs{ID: id}, &r) != nil {
				return nil, false
			}
			return r.Data, r.OK
		},
		EnrichBySession: func(externalID string, e sdk.CommentEnrichment) {
			_ = h.call("EnrichBySession", hostEnrichArgs{ExternalID: externalID, Enrichment: e}, nil)
		},
		SaveCookies: func(domain, header string) { fetch.SaveCookies(info.Name, domain, header) },

		GetResType: func(key string) (bool, bool) {
			var r hostResTypeReply
			if h.call("GetResType", hostKeyArgs{Key: key}, &r) != nil {
				return false, false
			}
			return r.Value, r.OK
		},
		TypeSuffix: func(mime string) (string, string) {
			var r hostTypeSuffixReply
			_ = h.call("TypeSuffix", hostMimeArgs{Mime: mime}, &r)
			return r.Classify, r.Suffix
		},
		Log: func(msg string) { log.Print(msg) },
	}
}

// lazyBody 是一次调用里的请求体或响应体: 适配器第一次读它时才向宿主取。
type lazyBody struct {
	h      *host
	callID string
	part   string
	mu     sync.Mutex
	loaded bool
	r      *bytes.Reader
	err    error
}

func (b *lazyBody) load() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.loaded {
		return
	}
	b.loaded = true
	data, err := b.h.readBody(b.callID, b.part)
	b.r, b.err = bytes.NewReader(data), err
}

func (b *lazyBody) Read(p []byte) (int, error) {
	b.load()
	if b.err != nil {
		return 0, b.err
	}
	return b.r.Read(p)
}

func (b *lazyBody) Close() error { return nil }

func (b *lazyBody) wasRead() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.loaded
}

// outgoingBody 决定返回给宿主的正文: 仍是原来那份且没有读过时返回 nil, 宿主保留原正文;
// 否则读出当前正文全部内容。
func outgoingBody(body io.ReadCloser, original *lazyBody) *[]byte {
	if body == nil {
		empty := []byte{}
		return &empty
	}
	if lb, ok := body.(*lazyBody); ok && lb == original && !lb.wasRead() {
		return nil
	}
	data, err := io.ReadAll(body)
	if err != nil {
		log.Printf("read body: %v", err)
	}
	if data == nil {
		data = []byte{}
	}
	return &data
}
