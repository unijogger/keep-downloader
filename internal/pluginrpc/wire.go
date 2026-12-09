package pluginrpc

import (
	"net/http"

	"github.com/unijogger/keep-downloader/internal/sdk"
)

// 协议第 1 版的参数与返回值, 字段名见 docs/plugin-protocol.md。

// ProtocolVersion 是本实现说的协议版本。
const ProtocolVersion = 1

type wireRequest struct {
	Method string      `json:"method"`
	URL    string      `json:"url"`
	Host   string      `json:"host"`
	Header http.Header `json:"header"`
	// Body 为 nil 表示没有读过也没有替换正文, 宿主保留原正文。
	Body *[]byte `json:"body,omitempty"`
}

type wireResponse struct {
	Status int         `json:"status"`
	Header http.Header `json:"header"`
	Body   *[]byte     `json:"body,omitempty"`
}

type DescribeArgs struct {
	Protocol int `json:"protocol"`
}

type AdapterInfo struct {
	Name     string `json:"name"`
	Title    string `json:"title"`
	Category string `json:"category"`
	// Fetch 为真表示适配器实现了 sdk.Fetcher, 它报出的条目有的要由它自己下载; 为假时宿主可以
	// 不经插件, 直接用通用下载器下载它的条目。
	Fetch bool `json:"fetch"`
}

type DescribeReply struct {
	Protocol int           `json:"protocol"`
	Plugins  []AdapterInfo `json:"plugins"`
}

type MatchArgs struct {
	Host string `json:"host"`
	Path string `json:"path"`
}

type MatchReply struct {
	Names []string `json:"names"`
}

type OnRequestArgs struct {
	CallID  string      `json:"call_id"`
	Name    string      `json:"name"`
	Request wireRequest `json:"request"`
}

type OnRequestReply struct {
	TookOver bool          `json:"took_over"`
	Request  *wireRequest  `json:"request"`
	Response *wireResponse `json:"response,omitempty"`
}

type OnResponseArgs struct {
	CallID   string       `json:"call_id"`
	Name     string       `json:"name"`
	Request  wireRequest  `json:"request"`
	Response wireResponse `json:"response"`
}

type OnResponseReply struct {
	TookOver bool          `json:"took_over"`
	Response *wireResponse `json:"response"`
}

type FetchArgs struct {
	JobID    string        `json:"job_id"`
	Media    sdk.MediaInfo `json:"media"`
	Dir      string        `json:"dir"`
	FileName string        `json:"file_name"`
}

type FetchReply struct {
	Handled bool   `json:"handled"`
	Path    string `json:"path"`
}

// 以下是插件调用宿主 Host.* 时的参数与返回值。

type hostSendArgs struct {
	Type string      `json:"type"`
	Data interface{} `json:"data"`
}

type hostKeyArgs struct {
	Key string `json:"key"`
}

type hostMarkedReply struct {
	Marked bool `json:"marked"`
}

type hostMimeArgs struct {
	Mime string `json:"mime"`
}

type hostTypeSuffixReply struct {
	Classify string `json:"classify"`
	Suffix   string `json:"suffix"`
}

type hostResTypeReply struct {
	Value bool `json:"value"`
	OK    bool `json:"ok"`
}

type hostSaveContentArgs struct {
	ID   string `json:"id"`
	Data []byte `json:"data"`
}

type hostIDArgs struct {
	ID string `json:"id"`
}

type hostGetContentReply struct {
	Data []byte `json:"data"`
	OK   bool   `json:"ok"`
}

type hostEnrichArgs struct {
	ExternalID string                `json:"external_id"`
	Enrichment sdk.CommentEnrichment `json:"enrichment"`
}

type hostConfigReply struct {
	Value interface{} `json:"value"`
}

type hostReadBodyArgs struct {
	CallID string `json:"call_id"`
	Part   string `json:"part"`
}

type hostReadBodyReply struct {
	Data []byte `json:"data"`
}

type hostProgressArgs struct {
	JobID   string `json:"job_id"`
	Message string `json:"message"`
}
