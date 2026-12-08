package proxy

import (
	"bytes"
	"compress/gzip"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/kedarkarkee/proxy_interceptor/internal/ca"
	"github.com/kedarkarkee/proxy_interceptor/internal/capture"
	"github.com/kedarkarkee/proxy_interceptor/internal/decode"
)

type harness struct {
	t     *testing.T
	store *capture.Store
	ca    *ca.CA
	p     *Proxy
	url   *url.URL
}

func newHarness(t *testing.T, mutate func(*Settings)) *harness {
	t.Helper()
	authority, err := ca.New()
	if err != nil {
		t.Fatal(err)
	}
	store := capture.NewStore(capture.Limits{})
	s := DefaultSettings()
	s.UpstreamInsecure = true // httptest TLS servers are self-signed
	if mutate != nil {
		mutate(&s)
	}
	p, err := New(store, authority, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Stop() })
	u, _ := url.Parse("http://" + p.Addr().String())
	return &harness{t: t, store: store, ca: authority, p: p, url: u}
}

// client mimics the Flutter/Dio setup: proxy configured, any certificate accepted.
func (h *harness) client() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy:              http.ProxyURL(h.url),
			TLSClientConfig:    &tls.Config{InsecureSkipVerify: true}, //nolint:gosec
			DisableCompression: true,
		},
		Timeout: 10 * time.Second,
	}
}

// waitDone waits until the store has n entries in a final state.
func (h *harness) waitDone(n int) []*capture.Entry {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		all := h.store.Snapshot(nil)
		done := 0
		for _, e := range all {
			if e.State != capture.StatePending {
				done++
			}
		}
		if len(all) >= n && done >= n {
			return all
		}
		time.Sleep(10 * time.Millisecond)
	}
	all := h.store.Snapshot(nil)
	for _, e := range all {
		h.t.Logf("entry %d %s %s state=%s err=%s", e.ID, e.Method, e.URL, e.State, e.Error)
	}
	h.t.Fatalf("timed out waiting for %d finished entries (have %d)", n, len(all))
	return nil
}

func TestPlainHTTP(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Test", "yes")
		fmt.Fprintf(w, `{"path":%q,"ua":%q}`, r.URL.RequestURI(), r.UserAgent())
	}))
	defer up.Close()
	h := newHarness(t, nil)

	req, _ := http.NewRequest("GET", up.URL+"/hello?a=1", nil)
	req.Header.Set("User-Agent", "Dart/3.5 (dart:io)")
	resp, err := h.client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"/hello?a=1"`) {
		t.Fatalf("bad response %d %s", resp.StatusCode, body)
	}

	e := h.waitDone(1)[0]
	if e.State != capture.StateComplete || e.Status != 200 || e.Method != "GET" {
		t.Fatalf("unexpected entry: %+v", e)
	}
	if e.URL != up.URL+"/hello?a=1" || e.Scheme != "http" || e.Intercepted {
		t.Fatalf("url/scheme wrong: %s %s %v", e.URL, e.Scheme, e.Intercepted)
	}
	if e.RespHeaders.Get("X-Test") != "yes" || e.ReqHeaders.Get("User-Agent") != "Dart/3.5 (dart:io)" {
		t.Fatalf("headers not captured: %v %v", e.RespHeaders, e.ReqHeaders)
	}
	if string(e.RespBody.Data) != string(body) || e.RespBody.Size != int64(len(body)) {
		t.Fatalf("body mismatch: %q vs %q", e.RespBody.Data, body)
	}
	if e.Summarize().ResourceType != "xhr" {
		t.Fatalf("resource type = %s", e.Summarize().ResourceType)
	}
	if e.Timings.Total <= 0 || e.Timings.Wait < 0 {
		t.Fatalf("timings not recorded: %+v", e.Timings)
	}
	if len(h.p.Clients()) != 1 || h.p.Clients()[0].IP != "127.0.0.1" {
		t.Fatalf("client not tracked: %+v", h.p.Clients())
	}
}

func TestHTTPSInterceptPOST(t *testing.T) {
	var gotBody string
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		io.WriteString(w, `{"ok":true}`)
	}))
	defer up.Close()
	h := newHarness(t, nil)

	c := h.client()
	resp, err := c.Post(up.URL+"/api/items", "application/json", strings.NewReader(`{"name":"widget"}`))
	if err != nil {
		t.Fatal(err)
	}
	// The client must have seen our certificate, not the upstream one.
	if resp.TLS == nil || resp.TLS.PeerCertificates[0].Issuer.CommonName != h.ca.Certificate().Subject.CommonName {
		t.Fatalf("connection was not intercepted")
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if gotBody != `{"name":"widget"}` {
		t.Fatalf("upstream got %q", gotBody)
	}

	e := h.waitDone(1)[0]
	if !e.Intercepted || e.Scheme != "https" || e.Status != 201 || e.Method != "POST" {
		t.Fatalf("unexpected entry: %+v", e)
	}
	if e.URL != up.URL+"/api/items" {
		t.Fatalf("url = %s want %s", e.URL, up.URL+"/api/items")
	}
	if string(e.ReqBody.Data) != `{"name":"widget"}` || string(e.RespBody.Data) != `{"ok":true}` {
		t.Fatalf("bodies: req=%q resp=%q", e.ReqBody.Data, e.RespBody.Data)
	}
	if e.Timings.TLS < 0 || e.Timings.Connect < 0 {
		t.Fatalf("expected upstream connect+tls timings: %+v", e.Timings)
	}
}

func TestHTTPSKeepAliveMultipleRequests(t *testing.T) {
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.URL.Path)
	}))
	defer up.Close()
	h := newHarness(t, nil)
	c := h.client()
	for i := range 5 {
		resp, err := c.Get(fmt.Sprintf("%s/n/%d", up.URL, i))
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	all := h.waitDone(5)
	for i, e := range all {
		if !strings.HasSuffix(e.URL, fmt.Sprintf("/n/%d", i)) || e.Status != 200 {
			t.Fatalf("entry %d: %s %d", i, e.URL, e.Status)
		}
	}
}

func TestUpstreamCertVerification(t *testing.T) {
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer up.Close()
	h := newHarness(t, func(s *Settings) { s.UpstreamInsecure = false })
	resp, err := h.client().Get(up.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", resp.StatusCode)
	}
	e := h.waitDone(1)[0]
	if e.State != capture.StateError || !strings.Contains(e.Error, "certificate") {
		t.Fatalf("expected certificate error, got %q", e.Error)
	}
}

func TestGzipPassthroughAndDecode(t *testing.T) {
	payload := strings.Repeat(`{"k":"value"}`, 200)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "application/json")
		gz := gzip.NewWriter(w)
		io.WriteString(gz, payload)
		gz.Close()
	}))
	defer up.Close()
	h := newHarness(t, nil)
	resp, err := h.client().Get(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatal("proxy must not strip Content-Encoding")
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("client did not receive gzip bytes: %v", err)
	}
	zr.Close()
	e := h.waitDone(1)[0]
	dec, err := decode.Body(e.RespHeaders.Get("Content-Encoding"), e.RespBody.Data)
	if err != nil || string(dec) != payload {
		t.Fatalf("decode failed: %v", err)
	}
}

func TestBodyTruncation(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 100_000)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Write(big)
	}))
	defer up.Close()
	h := newHarness(t, func(s *Settings) { s.MaxBodyBytes = 1024 })
	resp, err := h.client().Post(up.URL, "application/octet-stream", bytes.NewReader(big))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if len(got) != len(big) {
		t.Fatalf("client got %d bytes, want %d", len(got), len(big))
	}
	e := h.waitDone(1)[0]
	for name, b := range map[string]capture.Body{"req": e.ReqBody, "resp": e.RespBody} {
		if len(b.Data) != 1024 || b.Size != int64(len(big)) || !b.Truncated {
			t.Fatalf("%s body: len=%d size=%d truncated=%v", name, len(b.Data), b.Size, b.Truncated)
		}
	}
}

func TestStreamingResponse(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := range 3 {
			fmt.Fprintf(w, "data: %d\n\n", i)
			w.(http.Flusher).Flush()
			time.Sleep(20 * time.Millisecond)
		}
	}))
	defer up.Close()
	h := newHarness(t, nil)
	resp, err := h.client().Get(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	e := h.waitDone(1)[0]
	if string(e.RespBody.Data) != string(b) || !strings.Contains(string(b), "data: 2") {
		t.Fatalf("stream body mismatch: %q", e.RespBody.Data)
	}
	if e.RespHeaders.Get("Transfer-Encoding") != "chunked" {
		t.Fatalf("expected chunked transfer-encoding recorded, got %v", e.RespHeaders)
	}
}

func TestUpstreamDown(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	h := newHarness(t, nil)
	resp, err := h.client().Get("http://" + addr + "/x")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 502 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	e := h.waitDone(1)[0]
	if e.State != capture.StateError || e.Error == "" {
		t.Fatalf("expected error entry: %+v", e)
	}
}

func TestPassthroughHost(t *testing.T) {
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "secret")
	}))
	defer up.Close()
	h := newHarness(t, func(s *Settings) { s.PassthroughHosts = []string{"127.0.0.1"} })
	resp, err := h.client().Get(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if !resp.TLS.PeerCertificates[0].Equal(up.Certificate()) {
		t.Fatal("passthrough should expose the real upstream certificate")
	}
	h.client().Transport.(*http.Transport).CloseIdleConnections()
	h.p.Stop() // closes the tunnel so the entry completes
	e := h.waitDone(1)[0]
	if e.Kind != capture.KindTunnel || e.BytesDown == 0 || e.BytesUp == 0 {
		t.Fatalf("unexpected tunnel entry: %+v", e)
	}
}

func TestPinnedClientAutoPassthrough(t *testing.T) {
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ok")
	}))
	defer up.Close()
	h := newHarness(t, nil)
	pool := x509.NewCertPool()
	pool.AddCert(up.Certificate())
	strict := &http.Client{Transport: &http.Transport{
		Proxy:           http.ProxyURL(h.url),
		TLSClientConfig: &tls.Config{RootCAs: pool},
	}, Timeout: 5 * time.Second}

	if _, err := strict.Get(up.URL); err == nil {
		t.Fatal("strict client should reject the proxy certificate")
	}
	e := h.waitDone(1)[0]
	if e.Kind != capture.KindTunnel || e.State != capture.StateError || !strings.Contains(e.Error, "TLS handshake") {
		t.Fatalf("expected handshake failure entry: %+v", e)
	}
	if got := h.p.AutoPassthroughHosts(); len(got) != 1 || got[0] != "127.0.0.1" {
		t.Fatalf("auto passthrough = %v", got)
	}
	// Second attempt is tunnelled, so the pinned client now works.
	resp, err := strict.Get(up.URL)
	if err != nil {
		t.Fatalf("second attempt should be tunnelled: %v", err)
	}
	resp.Body.Close()
}

func TestSelfRequestServedLocally(t *testing.T) {
	h := newHarness(t, nil)
	h.p.LocalHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "local:"+r.URL.Path)
	})
	// Directly (as a browser on the LAN would) ...
	resp, err := http.Get(h.url.String() + "/cert")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "local:/cert" {
		t.Fatalf("got %q", b)
	}
	// ... and through the proxy to itself (must not loop).
	resp, err = h.client().Get(h.url.String() + "/cert")
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "local:/cert" {
		t.Fatalf("got %q", b)
	}
	if h.store.Len() != 0 {
		t.Fatalf("local requests should not be recorded")
	}
}

func TestClientAllowList(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer up.Close()
	h := newHarness(t, func(s *Settings) { s.AllowedClients = []string{"10.9.9.0/24"} })
	resp, err := h.client().Get(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("status = %d, want 403", resp.StatusCode)
	}
	if err := h.p.SetSettings(Settings{AllowedClients: []string{"not-an-ip"}}); err == nil {
		t.Fatal("invalid filter accepted")
	}
	s := h.p.Settings()
	s.AllowedClients = []string{"127.0.0.1"}
	if err := h.p.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	resp, err = h.client().Get(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d after allowing", resp.StatusCode)
	}
}

func TestWebSocketThroughMITM(t *testing.T) {
	var sawExt string
	upgrader := websocket.Upgrader{EnableCompression: true}
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawExt = r.Header.Get("Sec-Websocket-Extensions")
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			mt, msg, err := c.ReadMessage()
			if err != nil {
				return
			}
			c.WriteMessage(mt, append([]byte("echo:"), msg...))
		}
	}))
	defer up.Close()
	h := newHarness(t, nil)

	d := websocket.Dialer{
		Proxy:             http.ProxyURL(h.url),
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true}, //nolint:gosec
		EnableCompression: true,
	}
	wsURL := "wss" + strings.TrimPrefix(up.URL, "https") + "/socket"
	c, _, err := d.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("L", 70_000) // exercises 64-bit length + masking across reads
	for _, m := range []string{"hello", long} {
		if err := c.WriteMessage(websocket.TextMessage, []byte(m)); err != nil {
			t.Fatal(err)
		}
		_, got, err := c.ReadMessage()
		if err != nil || string(got) != "echo:"+m {
			t.Fatalf("echo failed: %v", err)
		}
	}
	c.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "bye"))
	c.Close()

	if sawExt != "" {
		t.Fatalf("Sec-WebSocket-Extensions should be stripped, upstream saw %q", sawExt)
	}
	e := h.waitDone(1)[0]
	if e.Kind != capture.KindWebSocket || e.Status != 101 || e.URL != wsURL {
		t.Fatalf("unexpected ws entry: kind=%s status=%d url=%s", e.Kind, e.Status, e.URL)
	}
	var texts []string
	for _, m := range e.WSMessages {
		if m.Opcode == 1 {
			dir := "S"
			if m.FromClient {
				dir = "C"
			}
			s := string(m.Data)
			if len(s) > 10 {
				s = s[:10]
			}
			texts = append(texts, dir+":"+s)
		}
	}
	want := []string{"C:hello", "S:echo:hello", "C:LLLLLLLLLL", "S:echo:LLLLL"}
	if strings.Join(texts, ",") != strings.Join(want, ",") {
		t.Fatalf("ws messages = %v, want %v", texts, want)
	}
	for _, m := range e.WSMessages {
		if m.FromClient && m.Opcode == 1 && m.Size == int64(len(long)) && string(m.Data) != long {
			t.Fatal("long masked message not decoded correctly")
		}
	}
}
