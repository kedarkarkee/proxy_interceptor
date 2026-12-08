package api

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kedarkarkee/proxy_interceptor/internal/ca"
	"github.com/kedarkarkee/proxy_interceptor/internal/capture"
	"github.com/kedarkarkee/proxy_interceptor/internal/config"
	"github.com/kedarkarkee/proxy_interceptor/internal/proxy"
)

func freePort(t *testing.T) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

type fixture struct {
	t     *testing.T
	srv   *Server
	ui    *httptest.Server
	store *capture.Store
	dir   string
}

func newFixture(t *testing.T) *fixture {
	authority, _ := ca.New()
	store := capture.NewStore(capture.Limits{})
	s := proxy.DefaultSettings()
	p, err := proxy.New(store, authority, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Port = freePort(t)
	srv := New(&Server{Store: store, Proxy: p, CA: authority, ConfigDir: dir, Version: "test"}, cfg)
	ui := httptest.NewServer(srv)
	t.Cleanup(func() { ui.Close(); p.Stop() })
	return &fixture{t: t, srv: srv, ui: ui, store: store, dir: dir}
}

func (f *fixture) do(method, path string, body any) (*http.Response, []byte) {
	f.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, f.ui.URL+path, rd)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func (f *fixture) proxyClient() *http.Client {
	addr := f.srv.Proxy.Addr().String()
	u, _ := url.Parse("http://" + addr)
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u), DisableCompression: true}, Timeout: 5 * time.Second}
}

func TestStartStopAndStatus(t *testing.T) {
	f := newFixture(t)
	if err := f.srv.StartProxy(0); err != nil {
		t.Fatal(err)
	}
	_, b := f.do("GET", "/api/status", nil)
	var st statusResponse
	json.Unmarshal(b, &st)
	if !st.Running || st.Port != f.srv.cfg.Port || st.CA.Fingerprint == "" || st.Desktop {
		t.Fatalf("status: %s", b)
	}
	// Port in use by something else gives a friendly error.
	busy, _ := net.Listen("tcp", ":0")
	defer busy.Close()
	resp, b := f.do("POST", "/api/proxy/start", map[string]int{"port": busy.Addr().(*net.TCPAddr).Port})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(b), "already in use") {
		t.Fatalf("expected friendly conflict, got %d %s", resp.StatusCode, b)
	}
	newPort := freePort(t)
	if resp, b := f.do("POST", "/api/proxy/start", map[string]int{"port": newPort}); resp.StatusCode != 200 {
		t.Fatalf("restart on new port failed: %s", b)
	}
	cfg, _ := config.Load(f.dir)
	if cfg.Port != newPort {
		t.Fatalf("port not persisted: %d", cfg.Port)
	}
	f.do("POST", "/api/proxy/stop", nil)
	if f.srv.Proxy.Running() {
		t.Fatal("still running after stop")
	}
}

func TestHostAndOriginProtection(t *testing.T) {
	f := newFixture(t)
	req, _ := http.NewRequest("GET", f.ui.URL+"/api/status", nil)
	req.Host = "evil.example.com"
	resp, _ := http.DefaultClient.Do(req)
	if resp.StatusCode != 403 {
		t.Fatalf("DNS-rebinding host accepted: %d", resp.StatusCode)
	}
	req, _ = http.NewRequest("POST", f.ui.URL+"/api/clear", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	resp, _ = http.DefaultClient.Do(req)
	if resp.StatusCode != 403 {
		t.Fatalf("cross-origin POST accepted: %d", resp.StatusCode)
	}
	req, _ = http.NewRequest("POST", f.ui.URL+"/api/clear", nil)
	req.Header.Set("Origin", f.ui.URL)
	resp, _ = http.DefaultClient.Do(req)
	if resp.StatusCode != 200 {
		t.Fatalf("same-origin POST rejected: %d", resp.StatusCode)
	}
}

func TestEntriesDetailBodies(t *testing.T) {
	f := newFixture(t)
	if err := f.srv.StartProxy(0); err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Add("Set-Cookie", "a=1; HttpOnly")
		gz := gzip.NewWriter(w)
		io.WriteString(gz, `{"items":[1,2,3]}`)
		gz.Close()
	}))
	defer up.Close()

	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	mw.WriteField("title", "hello")
	fw, _ := mw.CreateFormFile("avatar", "me.png")
	fw.Write([]byte{0x89, 'P', 'N', 'G'})
	mw.Close()
	req, _ := http.NewRequest("POST", up.URL+"/upload?x=1&y=two", &mp)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Cookie", "sid=s1")
	resp, err := f.proxyClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	var ch capture.Changes
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, b := f.do("GET", "/api/entries?epoch=0&since=0", nil)
		json.Unmarshal(b, &ch)
		if len(ch.Entries) == 1 && ch.Entries[0].State == capture.StateComplete {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(ch.Entries) != 1 || ch.Entries[0].State != capture.StateComplete {
		t.Fatalf("entry not complete: %+v", ch)
	}
	id := ch.Entries[0].ID
	path := "/api/entries/" + itoa(id)

	_, b := f.do("GET", path, nil)
	var d struct {
		Query        []map[string]string `json:"query"`
		ReqCookies   []map[string]any    `json:"reqCookies"`
		RespCookies  []map[string]any    `json:"respCookies"`
		RespBodyInfo bodyInfo            `json:"respBodyInfo"`
		FormParts    []formPart          `json:"formParts"`
	}
	json.Unmarshal(b, &d)
	if len(d.Query) != 2 || d.Query[1]["value"] != "two" {
		t.Fatalf("query: %s", b)
	}
	if len(d.ReqCookies) != 1 || len(d.RespCookies) != 1 {
		t.Fatalf("cookies: %s", b)
	}
	if !d.RespBodyInfo.IsText || d.RespBodyInfo.Encoding != "gzip" || d.RespBodyInfo.DecodedSize != 17 || d.RespBodyInfo.Charset != "utf-8" {
		t.Fatalf("resp body info: %+v", d.RespBodyInfo)
	}
	if len(d.FormParts) != 2 || d.FormParts[0].Value != "hello" || d.FormParts[1].FileName != "me.png" || d.FormParts[1].Size != 4 {
		t.Fatalf("form parts: %+v", d.FormParts)
	}

	resp2, body := f.do("GET", path+"/body/res", nil)
	if string(body) != `{"items":[1,2,3]}` || !strings.Contains(resp2.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("decoded body: %q headers=%v", body, resp2.Header)
	}
	_, raw := f.do("GET", path+"/body/res?raw=1", nil)
	if len(raw) < 2 || raw[0] != 0x1f || raw[1] != 0x8b {
		t.Fatal("raw body should still be gzip")
	}
	_, curl := f.do("GET", path+"/curl", nil)
	if !strings.Contains(string(curl), "curl '"+up.URL+"/upload?x=1&y=two'") || !strings.HasPrefix(string(curl), "printf -- '--") {
		t.Fatalf("curl: %s", curl)
	}
	resp3, har := f.do("GET", "/api/export/har?ids="+itoa(id), nil)
	if !strings.Contains(resp3.Header.Get("Content-Disposition"), ".har") || !strings.Contains(string(har), `"version": "1.2"`) {
		t.Fatalf("har: %s", har[:min(200, len(har))])
	}
	if resp, _ := f.do("GET", "/api/entries/999", nil); resp.StatusCode != 404 {
		t.Fatalf("missing entry: %d", resp.StatusCode)
	}
	// Desktop-only endpoints are refused in headless mode.
	if resp, _ := f.do("POST", "/api/export/har/save", map[string]any{"ids": []uint64{id}}); resp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("har/save without desktop: %d", resp.StatusCode)
	}
}

func TestSettingsValidation(t *testing.T) {
	f := newFixture(t)
	s := proxy.DefaultSettings()
	s.AllowedClients = []string{"bogus"}
	if resp, _ := f.do("PUT", "/api/settings", s); resp.StatusCode != 400 {
		t.Fatalf("invalid settings accepted: %d", resp.StatusCode)
	}
	s.AllowedClients = []string{" 192.168.1.0/24 ", ""}
	s.PassthroughHosts = []string{"*.apple.com"}
	resp, b := f.do("PUT", "/api/settings", s)
	if resp.StatusCode != 200 {
		t.Fatalf("valid settings rejected: %s", b)
	}
	cfg, _ := config.Load(f.dir)
	if len(cfg.Proxy.AllowedClients) != 1 || cfg.Proxy.AllowedClients[0] != "192.168.1.0/24" || cfg.Proxy.PassthroughHosts[0] != "*.apple.com" {
		t.Fatalf("settings not normalised/persisted: %+v", cfg.Proxy)
	}
}

func TestQRAndCA(t *testing.T) {
	f := newFixture(t)
	resp, b := f.do("GET", "/api/qr?text=192.168.1.9:8888", nil)
	if resp.Header.Get("Content-Type") != "image/png" || !bytes.HasPrefix(b, []byte("\x89PNG")) {
		t.Fatal("qr is not a png")
	}
	_, pem := f.do("GET", "/api/ca/cert.pem", nil)
	if !bytes.HasPrefix(pem, []byte("-----BEGIN CERTIFICATE-----")) {
		t.Fatal("bad pem")
	}
}

func TestLocalHandler(t *testing.T) {
	authority, _ := ca.New()
	h := httptest.NewServer(LocalHandler(authority))
	defer h.Close()
	resp, _ := http.Get(h.URL + "/")
	b, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(b), authority.Fingerprint()) {
		t.Fatal("local page missing fingerprint")
	}
	resp, _ = http.Get(h.URL + "/cert.crt")
	der, _ := io.ReadAll(resp.Body)
	if !bytes.Equal(der, authority.CertDER()) {
		t.Fatal("bad der")
	}
}

func itoa(n uint64) string { return strconv.FormatUint(n, 10) }

func TestDeviceLabels(t *testing.T) {
	f := newFixture(t)
	if err := f.srv.StartProxy(0); err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer up.Close()
	req, _ := http.NewRequest("GET", up.URL, nil)
	req.Header.Set("X-QA-Device", "Pixel 7")
	resp, err := f.proxyClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	status := func() statusResponse {
		_, b := f.do("GET", "/api/status", nil)
		var st statusResponse
		json.Unmarshal(b, &st)
		return st
	}
	st := status()
	if len(st.Clients) != 1 || st.Clients[0].ID != "Pixel 7" || st.Clients[0].Name != "Pixel 7" {
		t.Fatalf("clients: %+v", st.Clients)
	}
	if resp, b := f.do("PUT", "/api/clients/label", map[string]string{"id": "Pixel 7", "label": " Ram's Pixel "}); resp.StatusCode != 200 {
		t.Fatalf("label: %s", b)
	}
	if c := status().Clients[0]; c.Name != "Ram's Pixel" || c.Label != "Ram's Pixel" || c.Device != "Pixel 7" {
		t.Fatalf("label not applied: %+v", c)
	}
	cfg, _ := config.Load(f.dir)
	if cfg.DeviceLabels["Pixel 7"] != "Ram's Pixel" {
		t.Fatalf("label not persisted: %+v", cfg.DeviceLabels)
	}
	f.do("PUT", "/api/clients/label", map[string]string{"id": "Pixel 7", "label": ""})
	if c := status().Clients[0]; c.Name != "Pixel 7" {
		t.Fatalf("label not removed: %+v", c)
	}
	if resp, _ := f.do("PUT", "/api/clients/label", map[string]string{"label": "x"}); resp.StatusCode != 400 {
		t.Fatal("missing id accepted")
	}
	_, har := f.do("GET", "/api/export/har", nil)
	if !strings.Contains(string(har), `"_device": "Pixel 7"`) {
		t.Fatal("HAR missing _device")
	}
}
