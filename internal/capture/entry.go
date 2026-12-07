// Package capture holds the in-memory record of every exchange that passes
// through the proxy, and the summaries the UI polls for.
package capture

import (
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Kind is the type of exchange recorded.
type Kind string

const (
	KindHTTP      Kind = "http"      // a normal request/response (plain or MITM'd HTTPS)
	KindWebSocket Kind = "websocket" // an upgraded connection; see Entry.WSMessages
	KindTunnel    Kind = "tunnel"    // an opaque CONNECT tunnel (passthrough or failed TLS)
)

// State is the lifecycle state of an entry.
type State string

const (
	StatePending  State = "pending"
	StateComplete State = "complete"
	StateError    State = "error"
)

// Body is a captured request or response body. Data holds at most the
// configured capture limit; Size is the full number of bytes seen.
type Body struct {
	Data      []byte `json:"-"`
	Size      int64  `json:"size"`
	Truncated bool   `json:"truncated"`
}

// Timings mirrors the HAR timing phases, in milliseconds. -1 means "not
// applicable" (e.g. DNS on a reused connection).
type Timings struct {
	DNS     float64 `json:"dns"`
	Connect float64 `json:"connect"`
	TLS     float64 `json:"tls"`
	Send    float64 `json:"send"`
	Wait    float64 `json:"wait"`
	Receive float64 `json:"receive"`
	Total   float64 `json:"total"`
}

// NoTimings returns Timings with every phase marked not-applicable.
func NoTimings() Timings {
	return Timings{DNS: -1, Connect: -1, TLS: -1, Send: -1, Wait: -1, Receive: -1, Total: -1}
}

// WSMessage is one WebSocket frame (or reassembled message) seen on an
// upgraded connection.
type WSMessage struct {
	Time       time.Time `json:"time"`
	FromClient bool      `json:"fromClient"`
	Opcode     int       `json:"opcode"` // 1 text, 2 binary, 8 close, 9 ping, 10 pong
	Data       []byte    `json:"data"`   // base64 in JSON
	Size       int64     `json:"size"`
	Truncated  bool      `json:"truncated"`
}

// Entry is one captured exchange.
type Entry struct {
	ID    uint64 `json:"id"`
	Seq   uint64 `json:"seq"` // store sequence number of the last change
	Kind  Kind   `json:"kind"`
	State State  `json:"state"`

	ClientAddr string `json:"clientAddr"`
	// Device is the X-QA-Device header value. When the request did not carry
	// it, it is inferred from the client IP (DeviceInferred).
	Device         string    `json:"device,omitempty"`
	DeviceInferred bool      `json:"deviceInferred,omitempty"`
	StartedAt      time.Time `json:"startedAt"`
	EndedAt        time.Time `json:"endedAt"`

	Method      string      `json:"method"`
	URL         string      `json:"url"`
	Scheme      string      `json:"scheme"`
	Host        string      `json:"host"`
	Path        string      `json:"path"` // path + query
	Proto       string      `json:"proto"`
	Intercepted bool        `json:"intercepted"` // HTTPS decrypted by the proxy
	ReqHeaders  http.Header `json:"reqHeaders"`
	ReqBody     Body        `json:"reqBody"`

	Status      int         `json:"status"`
	StatusText  string      `json:"statusText"`
	RespProto   string      `json:"respProto"`
	RespHeaders http.Header `json:"respHeaders"`
	RespBody    Body        `json:"respBody"`

	Timings    Timings `json:"timings"`
	ConnReused bool    `json:"connReused"`
	RemoteAddr string  `json:"remoteAddr"` // upstream server address

	Error string `json:"error,omitempty"`

	WSMessages []WSMessage `json:"wsMessages,omitempty"`
	BytesUp    int64       `json:"bytesUp"`   // client -> server (tunnels/websockets)
	BytesDown  int64       `json:"bytesDown"` // server -> client (tunnels/websockets)
}

// clone returns a copy that is safe to read without holding the store lock.
// Body byte slices are shared: they are never mutated after being committed.
func (e *Entry) clone() *Entry {
	c := *e
	c.ReqHeaders = e.ReqHeaders.Clone()
	c.RespHeaders = e.RespHeaders.Clone()
	c.WSMessages = slices.Clone(e.WSMessages)
	return &c
}

func (e *Entry) memSize() int64 {
	n := int64(len(e.ReqBody.Data) + len(e.RespBody.Data) + 512)
	for _, m := range e.WSMessages {
		n += int64(len(m.Data)) + 64
	}
	return n
}

// Summary is the compact row the network list needs.
type Summary struct {
	ID           uint64    `json:"id"`
	Seq          uint64    `json:"seq"`
	Kind         Kind      `json:"kind"`
	State        State     `json:"state"`
	Method       string    `json:"method"`
	URL          string    `json:"url"`
	Scheme       string    `json:"scheme"`
	Host         string    `json:"host"`
	Path         string    `json:"path"`
	Status       int       `json:"status"`
	MimeType     string    `json:"mimeType"`
	ResourceType string    `json:"resourceType"`
	ReqSize      int64     `json:"reqSize"`
	RespSize     int64     `json:"respSize"`
	StartedAt    time.Time `json:"startedAt"`
	Duration     float64   `json:"duration"` // ms, -1 while pending
	ClientAddr   string    `json:"clientAddr"`
	Device       string    `json:"device,omitempty"`
	Error        string    `json:"error,omitempty"`
	Intercepted  bool      `json:"intercepted"`
}

// Summarize builds the list row for an entry.
func (e *Entry) Summarize() Summary {
	s := Summary{
		ID: e.ID, Seq: e.Seq, Kind: e.Kind, State: e.State,
		Method: e.Method, URL: e.URL, Scheme: e.Scheme, Host: e.Host, Path: e.Path,
		Status: e.Status, ReqSize: e.ReqBody.Size, RespSize: e.RespBody.Size,
		StartedAt: e.StartedAt, Duration: -1, ClientAddr: e.ClientAddr, Device: e.Device,
		Error: e.Error, Intercepted: e.Intercepted,
	}
	if !e.EndedAt.IsZero() {
		s.Duration = float64(e.EndedAt.Sub(e.StartedAt).Microseconds()) / 1000
	}
	if e.Kind != KindHTTP {
		s.RespSize = e.BytesDown
		s.ReqSize = e.BytesUp
	}
	s.MimeType = MimeType(e.RespHeaders)
	s.ResourceType = ResourceType(e.Kind, s.MimeType, e.Path)
	return s
}

// MimeType returns the bare media type of a Content-Type header.
func MimeType(h http.Header) string {
	ct := h.Get("Content-Type")
	if ct == "" {
		return ""
	}
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(strings.SplitN(ct, ";", 2)[0]))
	}
	return mt
}

// ResourceType classifies an entry the way the DevTools "Type" column does.
func ResourceType(kind Kind, mimeType, path string) string {
	switch kind {
	case KindWebSocket:
		return "websocket"
	case KindTunnel:
		return "tunnel"
	}
	switch {
	case mimeType == "text/html" || mimeType == "application/xhtml+xml":
		return "document"
	case strings.Contains(mimeType, "javascript") || mimeType == "application/ecmascript":
		return "script"
	case mimeType == "text/css":
		return "stylesheet"
	case strings.HasPrefix(mimeType, "image/"):
		return "image"
	case strings.HasPrefix(mimeType, "font/") || strings.Contains(mimeType, "font"):
		return "font"
	case strings.HasPrefix(mimeType, "audio/") || strings.HasPrefix(mimeType, "video/"):
		return "media"
	case strings.Contains(mimeType, "json") || strings.Contains(mimeType, "xml") ||
		mimeType == "text/plain" || mimeType == "application/x-www-form-urlencoded" ||
		mimeType == "text/event-stream":
		return "xhr"
	case mimeType == "":
		return typeFromPath(path)
	}
	return "other"
}

func typeFromPath(path string) string {
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	dot := strings.LastIndexByte(path, '.')
	if dot < 0 || dot < strings.LastIndexByte(path, '/') {
		return "other"
	}
	switch strings.ToLower(path[dot+1:]) {
	case "js", "mjs":
		return "script"
	case "css":
		return "stylesheet"
	case "png", "jpg", "jpeg", "gif", "webp", "svg", "ico", "avif", "bmp":
		return "image"
	case "woff", "woff2", "ttf", "otf", "eot":
		return "font"
	case "html", "htm":
		return "document"
	case "mp4", "webm", "mp3", "wav", "ogg", "m4a", "mov":
		return "media"
	case "json":
		return "xhr"
	}
	return "other"
}
