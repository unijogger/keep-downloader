package pluginrpc

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/elazarl/goproxy"
	"github.com/unijogger/keep-downloader/internal/sdk"
)

// Plugin 是宿主调用的 Plugin.* 方法。
type Plugin struct {
	host     *host
	adapters []sdk.Plugin
	byName   map[string]sdk.Plugin
}

func newPluginService(h *host, adapters []sdk.Plugin) *Plugin {
	s := &Plugin{host: h, adapters: adapters, byName: map[string]sdk.Plugin{}}
	for _, a := range adapters {
		s.byName[a.Name()] = a
	}
	return s
}

func (s *Plugin) Describe(args *DescribeArgs, reply *DescribeReply) error {
	reply.Protocol = ProtocolVersion
	reply.Plugins = []AdapterInfo{}
	for _, a := range s.adapters {
		info := AdapterInfo{Name: a.Name(), Title: a.Name(), Category: "specific"}
		if t, ok := a.(sdk.Titled); ok {
			info.Title = t.Title()
		}
		if a.Category() == sdk.CategoryGeneric {
			info.Category = "generic"
		}
		_, info.Fetch = a.(sdk.Fetcher)
		reply.Plugins = append(reply.Plugins, info)
	}
	return nil
}

func (s *Plugin) Match(args *MatchArgs, reply *MatchReply) error {
	reply.Names = []string{}
	for _, a := range s.adapters {
		if a.Matches(args.Host, args.Path) {
			reply.Names = append(reply.Names, a.Name())
		}
	}
	return nil
}

func (s *Plugin) adapter(name string) (sdk.Plugin, error) {
	a, ok := s.byName[name]
	if !ok {
		return nil, fmt.Errorf("unknown adapter %q", name)
	}
	return a, nil
}

func (s *Plugin) buildRequest(callID string, w wireRequest) (*http.Request, *lazyBody, error) {
	body := &lazyBody{h: s.host, callID: callID, part: "request"}
	r, err := http.NewRequest(w.Method, w.URL, body)
	if err != nil {
		return nil, nil, err
	}
	r.Header = w.Header
	if r.Header == nil {
		r.Header = http.Header{}
	}
	if w.Host != "" {
		r.Host = w.Host
	}
	r.ContentLength = contentLength(r.Header)
	return r, body, nil
}

func contentLength(h http.Header) int64 {
	if n, err := strconv.ParseInt(h.Get("Content-Length"), 10, 64); err == nil {
		return n
	}
	return -1
}

func toWireRequest(r *http.Request, original *lazyBody) *wireRequest {
	return &wireRequest{
		Method: r.Method,
		URL:    r.URL.String(),
		Host:   r.Host,
		Header: r.Header,
		Body:   outgoingBody(r.Body, original),
	}
}

func toWireResponse(resp *http.Response, original *lazyBody) *wireResponse {
	return &wireResponse{
		Status: resp.StatusCode,
		Header: resp.Header,
		Body:   outgoingBody(resp.Body, original),
	}
}

// guard 把适配器的 panic 转成错误: 一个适配器出错不应该让整个插件进程退出。
func guard(what string, err *error) {
	if r := recover(); r != nil {
		log.Printf("%s panic: %v\n%s", what, r, debug.Stack())
		*err = fmt.Errorf("%s panic: %v", what, r)
	}
}

func (s *Plugin) OnRequest(args *OnRequestArgs, reply *OnRequestReply) (err error) {
	defer guard("OnRequest "+args.Name, &err)
	a, err := s.adapter(args.Name)
	if err != nil {
		return err
	}
	r, body, err := s.buildRequest(args.CallID, args.Request)
	if err != nil {
		return err
	}
	newReq, newResp := a.OnRequest(r, &goproxy.ProxyCtx{Req: r})
	reply.TookOver = newReq != nil || newResp != nil
	final := r
	if newReq != nil {
		final = newReq
	}
	reply.Request = toWireRequest(final, body)
	if newResp != nil {
		reply.Response = toWireResponse(newResp, nil)
	}
	return nil
}

func (s *Plugin) OnResponse(args *OnResponseArgs, reply *OnResponseReply) (err error) {
	defer guard("OnResponse "+args.Name, &err)
	a, err := s.adapter(args.Name)
	if err != nil {
		return err
	}
	r, _, err := s.buildRequest(args.CallID, args.Request)
	if err != nil {
		return err
	}
	body := &lazyBody{h: s.host, callID: args.CallID, part: "response"}
	header := args.Response.Header
	if header == nil {
		header = http.Header{}
	}
	resp := &http.Response{
		Status:        fmt.Sprintf("%d %s", args.Response.Status, http.StatusText(args.Response.Status)),
		StatusCode:    args.Response.Status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        header,
		Body:          body,
		ContentLength: contentLength(header),
		Request:       r,
	}
	newResp := a.OnResponse(resp, &goproxy.ProxyCtx{Req: r, Resp: resp})
	reply.TookOver = newResp != nil
	final := resp
	if newResp != nil {
		final = newResp
	}
	reply.Response = toWireResponse(final, body)
	return nil
}

func (s *Plugin) Fetch(args *FetchArgs, reply *FetchReply) (err error) {
	defer guard("Fetch", &err)
	name := args.Media.OtherData[sdk.OtherKeyAdapter]
	a, ok := s.byName[name]
	if !ok {
		return nil
	}
	f, ok := a.(sdk.Fetcher)
	if !ok {
		return nil
	}
	progress := func(msg string) {
		_ = s.host.call("Progress", hostProgressArgs{JobID: args.JobID, Message: msg}, nil)
	}
	path, handled, err := f.Fetch(context.Background(), args.Media, args.Dir, args.FileName, progress)
	if err != nil {
		return err
	}
	if !handled {
		return nil
	}
	if !insideDir(path, args.Dir) {
		return fmt.Errorf("下载结果 %s 不在目录 %s 之内", path, args.Dir)
	}
	reply.Handled, reply.Path = true, path
	return nil
}

func insideDir(path, dir string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
