// Package export converts captured entries to HAR, cURL and other forms.
package export

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kedarkarkee/proxy_interceptor/internal/capture"
	"github.com/kedarkarkee/proxy_interceptor/internal/decode"
)

// HAR 1.2 types (only the fields we populate).
type (
	HAR struct {
		Log HARLog `json:"log"`
	}
	HARLog struct {
		Version string     `json:"version"`
		Creator HARCreator `json:"creator"`
		Pages   []any      `json:"pages"`
		Entries []HAREntry `json:"entries"`
	}
	HARCreator struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	HAREntry struct {
		StartedDateTime string         `json:"startedDateTime"`
		Time            float64        `json:"time"`
		Request         HARRequest     `json:"request"`
		Response        HARResponse    `json:"response"`
		Cache           struct{}       `json:"cache"`
		Timings         HARTimings     `json:"timings"`
		ServerIPAddress string         `json:"serverIPAddress,omitempty"`
		ResourceType    string         `json:"_resourceType,omitempty"`
		Error           string         `json:"_error,omitempty"`
		ClientAddress   string         `json:"_clientAddress,omitempty"`
		Device          string         `json:"_device,omitempty"`
		WebSocket       []HARWSMessage `json:"_webSocketMessages,omitempty"`
	}
	HARNameValue struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	HARCookie struct {
		Name     string `json:"name"`
		Value    string `json:"value"`
		Path     string `json:"path,omitempty"`
		Domain   string `json:"domain,omitempty"`
		Expires  string `json:"expires,omitempty"`
		HTTPOnly bool   `json:"httpOnly,omitempty"`
		Secure   bool   `json:"secure,omitempty"`
	}
	HARRequest struct {
		Method      string         `json:"method"`
		URL         string         `json:"url"`
		HTTPVersion string         `json:"httpVersion"`
		Cookies     []HARCookie    `json:"cookies"`
		Headers     []HARNameValue `json:"headers"`
		QueryString []HARNameValue `json:"queryString"`
		PostData    *HARPostData   `json:"postData,omitempty"`
		HeadersSize int            `json:"headersSize"`
		BodySize    int64          `json:"bodySize"`
	}
	HARPostData struct {
		MimeType string `json:"mimeType"`
		Text     string `json:"text"`
		Encoding string `json:"_encoding,omitempty"`
	}
	HARResponse struct {
		Status      int            `json:"status"`
		StatusText  string         `json:"statusText"`
		HTTPVersion string         `json:"httpVersion"`
		Cookies     []HARCookie    `json:"cookies"`
		Headers     []HARNameValue `json:"headers"`
		Content     HARContent     `json:"content"`
		RedirectURL string         `json:"redirectURL"`
		HeadersSize int            `json:"headersSize"`
		BodySize    int64          `json:"bodySize"`
	}
	HARContent struct {
		Size     int64  `json:"size"`
		MimeType string `json:"mimeType"`
		Text     string `json:"text,omitempty"`
		Encoding string `json:"encoding,omitempty"`
	}
	HARTimings struct {
		Blocked float64 `json:"blocked"`
		DNS     float64 `json:"dns"`
		Connect float64 `json:"connect"`
		Send    float64 `json:"send"`
		Wait    float64 `json:"wait"`
		Receive float64 `json:"receive"`
		SSL     float64 `json:"ssl"`
	}
	HARWSMessage struct {
		Type   string  `json:"type"` // "send" or "receive"
		Time   float64 `json:"time"` // unix seconds
		Opcode int     `json:"opcode"`
		Data   string  `json:"data"`
	}
)

// BuildHAR converts entries to a HAR document.
func BuildHAR(entries []*capture.Entry, version string) HAR {
	h := HAR{Log: HARLog{
		Version: "1.2",
		Creator: HARCreator{Name: "Proxy Interceptor", Version: version},
		Pages:   []any{},
		Entries: make([]HAREntry, 0, len(entries)),
	}}
	for _, e := range entries {
		h.Log.Entries = append(h.Log.Entries, harEntry(e))
	}
	return h
}

func harEntry(e *capture.Entry) HAREntry {
	he := HAREntry{
		StartedDateTime: e.StartedAt.UTC().Format("2006-01-02T15:04:05.000Z"),
		Time:            nonNeg(e.Timings.Total),
		ResourceType:    e.Summarize().ResourceType,
		Error:           e.Error,
		ClientAddress:   e.ClientAddr,
		Device:          e.Device,
		ServerIPAddress: hostOf(e.RemoteAddr),
	}
	reqMime := capture.MimeType(e.ReqHeaders)
	he.Request = HARRequest{
		Method:      e.Method,
		URL:         e.URL,
		HTTPVersion: e.Proto,
		Cookies:     RequestCookies(e.ReqHeaders),
		Headers:     NameValues(e.ReqHeaders),
		QueryString: QueryParams(e.URL),
		HeadersSize: -1,
		BodySize:    e.ReqBody.Size,
	}
	if e.ReqBody.Size > 0 {
		body, _ := decode.Body(e.ReqHeaders.Get("Content-Encoding"), e.ReqBody.Data)
		pd := &HARPostData{MimeType: reqMime}
		if utf8.Valid(body) {
			pd.Text = string(body)
		} else {
			pd.Text = base64.StdEncoding.EncodeToString(body)
			pd.Encoding = "base64"
		}
		he.Request.PostData = pd
	}
	respBody, _ := decode.Body(e.RespHeaders.Get("Content-Encoding"), e.RespBody.Data)
	he.Response = HARResponse{
		Status:      e.Status,
		StatusText:  e.StatusText,
		HTTPVersion: e.RespProto,
		Cookies:     ResponseCookies(e.RespHeaders),
		Headers:     NameValues(e.RespHeaders),
		Content: HARContent{
			Size:     int64(len(respBody)),
			MimeType: e.RespHeaders.Get("Content-Type"),
		},
		RedirectURL: e.RespHeaders.Get("Location"),
		HeadersSize: -1,
		BodySize:    e.RespBody.Size,
	}
	if he.Response.HTTPVersion == "" {
		he.Response.HTTPVersion = e.Proto
	}
	if he.Response.Status == 0 {
		he.Response.StatusText = e.Error
	}
	if len(respBody) > 0 {
		if utf8.Valid(respBody) {
			he.Response.Content.Text = string(respBody)
		} else {
			he.Response.Content.Text = base64.StdEncoding.EncodeToString(respBody)
			he.Response.Content.Encoding = "base64"
		}
	}
	t := e.Timings
	he.Timings = HARTimings{
		Blocked: -1,
		DNS:     t.DNS,
		Connect: t.Connect,
		SSL:     t.TLS,
		Send:    nonNeg(t.Send),
		Wait:    nonNeg(t.Wait),
		Receive: nonNeg(t.Receive),
	}
	if t.Connect >= 0 && t.TLS >= 0 {
		he.Timings.Connect = t.Connect + t.TLS // HAR: connect includes ssl
	}
	for _, m := range e.WSMessages {
		typ := "receive"
		if m.FromClient {
			typ = "send"
		}
		data := string(m.Data)
		if m.Opcode == 2 || !utf8.Valid(m.Data) {
			data = base64.StdEncoding.EncodeToString(m.Data)
		}
		he.WebSocket = append(he.WebSocket, HARWSMessage{
			Type: typ, Time: float64(m.Time.UnixMicro()) / 1e6, Opcode: m.Opcode, Data: data,
		})
	}
	return he
}

func nonNeg(v float64) float64 {
	if v < 0 {
		return 0
	}
	return v
}

func hostOf(addr string) string {
	if i := strings.LastIndexByte(addr, ':'); i > 0 {
		return strings.Trim(addr[:i], "[]")
	}
	return addr
}

// NameValues flattens headers into a sorted name/value list.
func NameValues(h http.Header) []HARNameValue {
	out := []HARNameValue{}
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range h[k] {
			out = append(out, HARNameValue{Name: k, Value: v})
		}
	}
	return out
}

// QueryParams returns the query string of rawURL in order.
func QueryParams(rawURL string) []HARNameValue {
	out := []HARNameValue{}
	u, err := url.Parse(rawURL)
	if err != nil || u.RawQuery == "" {
		return out
	}
	for _, part := range strings.Split(u.RawQuery, "&") {
		if part == "" {
			continue
		}
		k, v, _ := strings.Cut(part, "=")
		ku, err1 := url.QueryUnescape(k)
		vu, err2 := url.QueryUnescape(v)
		if err1 != nil {
			ku = k
		}
		if err2 != nil {
			vu = v
		}
		out = append(out, HARNameValue{Name: ku, Value: vu})
	}
	return out
}

// RequestCookies parses Cookie headers.
func RequestCookies(h http.Header) []HARCookie {
	out := []HARCookie{}
	r := http.Request{Header: h}
	for _, c := range r.Cookies() {
		out = append(out, HARCookie{Name: c.Name, Value: c.Value})
	}
	return out
}

// ResponseCookies parses Set-Cookie headers.
func ResponseCookies(h http.Header) []HARCookie {
	out := []HARCookie{}
	if len(h.Values("Set-Cookie")) == 0 {
		return out
	}
	var buf bytes.Buffer
	buf.WriteString("HTTP/1.1 200 OK\r\n")
	for _, v := range h.Values("Set-Cookie") {
		buf.WriteString("Set-Cookie: " + v + "\r\n")
	}
	buf.WriteString("\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(&buf), nil)
	if err != nil {
		return out
	}
	for _, c := range resp.Cookies() {
		hc := HARCookie{Name: c.Name, Value: c.Value, Path: c.Path, Domain: c.Domain, HTTPOnly: c.HttpOnly, Secure: c.Secure}
		if !c.Expires.IsZero() {
			hc.Expires = c.Expires.UTC().Format(time.RFC3339)
		}
		out = append(out, hc)
	}
	return out
}
