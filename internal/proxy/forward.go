package proxy

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"strings"
	"sync"
	"time"

	"github.com/kedarkarkee/proxy_interceptor/internal/capture"
)

func newTransport(insecure bool) *http.Transport {
	d := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Transport{
		Proxy:                 nil, // never chain to the system proxy (it may be us)
		DialContext:           d.DialContext,
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: insecure}, //nolint:gosec // opt-in setting
		TLSHandshakeTimeout:   15 * time.Second,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          200,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: time.Second,
		DisableCompression:    true, // pass bodies through untouched; decode only for display
	}
}

type exchangeKey struct{}

// exchange is the per-request recording state carried in the request context.
type exchange struct {
	id       uint64
	scheme   string
	dialHost string
	reqBuf   *capture.LimitBuffer
	maxBody  int64

	mu         sync.Mutex
	start      time.Time
	dnsStart   time.Time
	dnsDone    time.Time
	connStart  time.Time
	connDone   time.Time
	tlsStart   time.Time
	tlsDone    time.Time
	gotConn    time.Time
	wrote      time.Time
	firstByte  time.Time
	reused     bool
	remoteAddr string

	finishOnce sync.Once
}

func exchangeFrom(ctx context.Context) *exchange {
	x, _ := ctx.Value(exchangeKey{}).(*exchange)
	return x
}

func since(a, b time.Time) float64 {
	if a.IsZero() || b.IsZero() || b.Before(a) {
		return -1
	}
	return float64(b.Sub(a).Microseconds()) / 1000
}

func (x *exchange) timings(end time.Time) capture.Timings {
	x.mu.Lock()
	defer x.mu.Unlock()
	t := capture.Timings{
		DNS:     since(x.dnsStart, x.dnsDone),
		Connect: since(x.connStart, x.connDone),
		TLS:     since(x.tlsStart, x.tlsDone),
		Send:    since(x.gotConn, x.wrote),
		Wait:    since(x.wrote, x.firstByte),
		Receive: since(x.firstByte, end),
		Total:   since(x.start, end),
	}
	if t.Send < 0 && !x.gotConn.IsZero() && !x.wrote.IsZero() {
		t.Send = 0
	}
	return t
}

// forward proxies req to scheme://dialHost and records the exchange.
func (p *Proxy) forward(w http.ResponseWriter, req *http.Request, scheme, dialHost string, intercepted bool) {
	s := p.settings.Load()
	host := req.Host
	if host == "" {
		host = dialHost
	}
	displayHost := stripDefaultPort(scheme, host)
	dev := p.devices.identify(req.RemoteAddr, req.Header.Get(s.DeviceHeader), req.UserAgent())
	e := &capture.Entry{
		Kind:           capture.KindHTTP,
		Device:         dev.device,
		DeviceInferred: dev.inferred,
		ClientAddr:     req.RemoteAddr,
		StartedAt:      time.Now(),
		Method:         req.Method,
		Scheme:         scheme,
		Host:           displayHost,
		Path:           req.URL.RequestURI(),
		Proto:          req.Proto,
		Intercepted:    intercepted,
		ReqHeaders:     req.Header.Clone(),
		Timings:        capture.NoTimings(),
	}
	if e.ReqHeaders == nil {
		e.ReqHeaders = http.Header{}
	}
	e.ReqHeaders.Set("Host", host)
	if len(req.TransferEncoding) > 0 {
		e.ReqHeaders.Set("Transfer-Encoding", strings.Join(req.TransferEncoding, ", "))
	}
	if isUpgrade(req.Header, "websocket") {
		e.Kind = capture.KindWebSocket
	}
	e.URL = scheme + "://" + displayHost + e.Path
	if e.Kind == capture.KindWebSocket {
		e.URL = map[string]string{"http": "ws", "https": "wss"}[scheme] + "://" + displayHost + e.Path
	}

	x := &exchange{
		id:       p.store.Add(e),
		scheme:   scheme,
		dialHost: dialHost,
		reqBuf:   &capture.LimitBuffer{Limit: s.MaxBodyBytes},
		maxBody:  s.MaxBodyBytes,
		start:    e.StartedAt,
	}
	if req.Body != nil && req.Body != http.NoBody {
		req.Body = &teeReadCloser{rc: req.Body, w: x.reqBuf}
	}
	p.handler.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), exchangeKey{}, x)))
}

func (p *Proxy) newReverseProxy() http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			x := exchangeFrom(pr.In.Context())
			pr.Out.URL.Scheme = x.scheme
			pr.Out.URL.Host = x.dialHost
			// Keep the client's Host header (Rewrite does not reset Out.Host).
			// Ask for uncompressed WebSocket frames so they can be displayed.
			pr.Out.Header.Del("Sec-Websocket-Extensions")
		},
		Transport:      &tracingTransport{p: p},
		FlushInterval:  100 * time.Millisecond,
		ModifyResponse: p.modifyResponse,
		ErrorHandler:   p.errorHandler,
		ErrorLog:       log.New(io.Discard, "", 0),
	}
}

type tracingTransport struct{ p *Proxy }

func (t *tracingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr := t.p.secureTransport
	if t.p.settings.Load().UpstreamInsecure {
		tr = t.p.insecureTransport
	}
	x := exchangeFrom(req.Context())
	if x == nil {
		return tr.RoundTrip(req)
	}
	now := func(f *time.Time) func() {
		return func() {
			x.mu.Lock()
			if f.IsZero() {
				*f = time.Now()
			}
			x.mu.Unlock()
		}
	}
	setLast := func(f *time.Time) {
		x.mu.Lock()
		*f = time.Now()
		x.mu.Unlock()
	}
	trace := &httptrace.ClientTrace{
		DNSStart:          func(httptrace.DNSStartInfo) { now(&x.dnsStart)() },
		DNSDone:           func(httptrace.DNSDoneInfo) { setLast(&x.dnsDone) },
		ConnectStart:      func(string, string) { now(&x.connStart)() },
		ConnectDone:       func(string, string, error) { setLast(&x.connDone) },
		TLSHandshakeStart: now(&x.tlsStart),
		TLSHandshakeDone:  func(tls.ConnectionState, error) { setLast(&x.tlsDone) },
		GotConn: func(info httptrace.GotConnInfo) {
			x.mu.Lock()
			x.gotConn = time.Now()
			x.reused = info.Reused
			if info.Conn != nil {
				x.remoteAddr = info.Conn.RemoteAddr().String()
			}
			x.mu.Unlock()
		},
		WroteRequest:         func(httptrace.WroteRequestInfo) { setLast(&x.wrote) },
		GotFirstResponseByte: now(&x.firstByte),
	}
	return tr.RoundTrip(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
}

func (p *Proxy) modifyResponse(resp *http.Response) error {
	x := exchangeFrom(resp.Request.Context())
	if x == nil {
		return nil
	}
	hdr := resp.Header.Clone()
	if hdr == nil {
		hdr = http.Header{}
	}
	if len(resp.TransferEncoding) > 0 {
		hdr.Set("Transfer-Encoding", strings.Join(resp.TransferEncoding, ", "))
	}
	x.mu.Lock()
	reused, remote := x.reused, x.remoteAddr
	x.mu.Unlock()
	p.store.Update(x.id, func(e *capture.Entry) {
		e.Status = resp.StatusCode
		e.StatusText = http.StatusText(resp.StatusCode)
		if _, after, ok := strings.Cut(resp.Status, " "); ok && after != "" {
			e.StatusText = after
		}
		e.RespProto = resp.Proto
		e.RespHeaders = hdr
		e.ConnReused = reused
		e.RemoteAddr = remote
		e.ReqBody = x.reqBuf.Body()
	})
	if resp.StatusCode == http.StatusSwitchingProtocols {
		if rwc, ok := resp.Body.(io.ReadWriteCloser); ok {
			resp.Body = newWSRecorder(p, x, rwc)
		}
		return nil
	}
	buf := &capture.LimitBuffer{Limit: x.maxBody}
	resp.Body = &respRecorder{rc: resp.Body, buf: buf, p: p, x: x}
	return nil
}

func (p *Proxy) errorHandler(w http.ResponseWriter, req *http.Request, err error) {
	x := exchangeFrom(req.Context())
	msg := err.Error()
	clientGone := errors.Is(err, context.Canceled) || req.Context().Err() != nil
	if clientGone {
		msg = "canceled by client"
	}
	if x != nil {
		x.finishOnce.Do(func() {
			end := time.Now()
			t := x.timings(end)
			p.store.Update(x.id, func(e *capture.Entry) {
				e.State = capture.StateError
				e.Error = msg
				e.EndedAt = end
				e.Timings = t
				e.ReqBody = x.reqBuf.Body()
			})
		})
	}
	if clientGone {
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Proxy-Interceptor-Error", "1")
	w.WriteHeader(http.StatusBadGateway)
	_, _ = io.WriteString(w, "Proxy Interceptor could not reach the server: "+err.Error()+"\n")
}

// teeReadCloser copies everything read into w.
type teeReadCloser struct {
	rc io.ReadCloser
	w  io.Writer
}

func (t *teeReadCloser) Read(b []byte) (int, error) {
	n, err := t.rc.Read(b)
	if n > 0 {
		_, _ = t.w.Write(b[:n])
	}
	return n, err
}

func (t *teeReadCloser) Close() error { return t.rc.Close() }

// respRecorder captures the response body as it streams to the client and
// finalises the entry when the body is closed.
type respRecorder struct {
	rc     io.ReadCloser
	buf    *capture.LimitBuffer
	p      *Proxy
	x      *exchange
	sawEOF bool
	err    error
}

func (r *respRecorder) Read(b []byte) (int, error) {
	n, err := r.rc.Read(b)
	if n > 0 {
		_, _ = r.buf.Write(b[:n])
	}
	if err == io.EOF {
		r.sawEOF = true
	} else if err != nil && r.err == nil {
		r.err = err
	}
	return n, err
}

func (r *respRecorder) Close() error {
	err := r.rc.Close()
	r.x.finishOnce.Do(func() {
		end := time.Now()
		t := r.x.timings(end)
		body := r.buf.Body()
		reqBody := r.x.reqBuf.Body()
		r.p.store.Update(r.x.id, func(e *capture.Entry) {
			e.EndedAt = end
			e.Timings = t
			e.RespBody = body
			e.ReqBody = reqBody
			switch {
			case r.sawEOF:
				e.State = capture.StateComplete
			case r.err != nil:
				e.State = capture.StateError
				e.Error = "response body interrupted: " + r.err.Error()
			default:
				e.State = capture.StateError
				e.Error = "response aborted before completion (client disconnected?)"
			}
		})
	})
	return err
}

func isUpgrade(h http.Header, proto string) bool {
	if !headerHasToken(h, "Connection", "upgrade") {
		return false
	}
	return strings.EqualFold(h.Get("Upgrade"), proto)
}

func headerHasToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, t := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}

func stripDefaultPort(scheme, host string) string {
	if h, port, err := net.SplitHostPort(host); err == nil {
		if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
			if strings.Contains(h, ":") {
				return "[" + h + "]"
			}
			return h
		}
	}
	return host
}
