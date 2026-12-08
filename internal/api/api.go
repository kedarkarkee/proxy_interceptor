// Package api is the HTTP backend for the UI: proxy control, captured
// entries, bodies, exports and the static frontend.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/kedarkarkee/proxy_interceptor/internal/ca"
	"github.com/kedarkarkee/proxy_interceptor/internal/capture"
	"github.com/kedarkarkee/proxy_interceptor/internal/config"
	"github.com/kedarkarkee/proxy_interceptor/internal/decode"
	"github.com/kedarkarkee/proxy_interceptor/internal/export"
	"github.com/kedarkarkee/proxy_interceptor/internal/netinfo"
	"github.com/kedarkarkee/proxy_interceptor/internal/proxy"
	"github.com/kedarkarkee/proxy_interceptor/internal/update"
)

// Desktop exposes native features when running inside the desktop window.
// It is nil in headless mode, where the browser handles downloads/clipboard.
type Desktop interface {
	// SaveFile shows a save dialog and writes data. Returns "" if cancelled.
	SaveFile(title, defaultName string, data []byte) (string, error)
	SetClipboard(text string) error
	OpenURL(url string) error
}

// Server wires the proxy, store and CA to HTTP endpoints.
type Server struct {
	Store     *capture.Store
	Proxy     *proxy.Proxy
	CA        *ca.CA
	ConfigDir string // "" disables persistence
	Version   string
	Static    fs.FS // frontend files; may be nil in tests
	Desktop   Desktop
	UIURL     string       // URL of the local UI server, shown for "open in browser"
	Log       *slog.Logger // optional; requests are logged at debug level
	Updater   Updater      // optional; nil disables the update endpoints
	Quit      func()       // ends the app (used after installing an update)

	mu       sync.Mutex
	cfg      config.Config
	startErr string
	mux      *http.ServeMux
}

// New builds the server. cfg is the loaded configuration; its port is used by
// StartProxy when no port is given.
func New(s *Server, cfg config.Config) *Server {
	s.cfg = cfg
	s.mux = http.NewServeMux()
	s.routes()
	return s
}

// ServeHTTP implements http.Handler with DNS-rebinding and CSRF protection:
// only loopback (or the desktop webview) hosts are accepted, and state
// changing requests from foreign origins are refused.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.Log != nil {
		s.Log.Debug("ui request", "method", r.Method, "host", r.Host, "path", r.URL.Path)
	}
	if !allowedHost(r.Host) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if o := r.Header.Get("Origin"); o != "" && o != "null" {
			u, err := url.Parse(o)
			if err != nil || !allowedHost(u.Host) {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	s.mux.ServeHTTP(w, r)
}

func allowedHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	switch host {
	case "localhost", "wails", "wails.localhost", "":
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /api/status", s.handleStatus)
	m.HandleFunc("POST /api/proxy/start", s.handleStart)
	m.HandleFunc("POST /api/proxy/stop", s.handleStop)
	m.HandleFunc("PUT /api/settings", s.handleSettings)
	m.HandleFunc("POST /api/auto-passthrough/reset", func(w http.ResponseWriter, r *http.Request) {
		s.Proxy.ResetAutoPassthrough()
		writeJSON(w, map[string]bool{"ok": true})
	})
	m.HandleFunc("PUT /api/clients/label", s.handleLabel)
	m.HandleFunc("POST /api/clients/clear", func(w http.ResponseWriter, r *http.Request) {
		s.Proxy.ClearClients()
		writeJSON(w, map[string]bool{"ok": true})
	})

	m.HandleFunc("GET /api/entries", s.handleEntries)
	m.HandleFunc("GET /api/entries/{id}", s.handleEntry)
	m.HandleFunc("GET /api/entries/{id}/body/{which}", s.handleBody)
	m.HandleFunc("GET /api/entries/{id}/curl", s.handleCurl)
	m.HandleFunc("POST /api/entries/{id}/body/{which}/save", s.handleBodySave)
	m.HandleFunc("POST /api/clear", func(w http.ResponseWriter, r *http.Request) {
		s.Store.Clear()
		writeJSON(w, map[string]bool{"ok": true})
	})
	m.HandleFunc("POST /api/pause", s.handlePause)

	m.HandleFunc("GET /api/export/har", s.handleHAR)
	m.HandleFunc("POST /api/export/har/save", s.handleHARSave)

	m.HandleFunc("GET /api/ca/cert.pem", s.handleCAPem)
	m.HandleFunc("GET /api/ca/cert.crt", s.handleCADer)
	m.HandleFunc("POST /api/ca/save", s.handleCASave)

	m.HandleFunc("POST /api/clipboard", s.handleClipboard)
	m.HandleFunc("POST /api/open", s.handleOpen)
	m.HandleFunc("GET /api/qr", s.handleQR)
	s.updateRoutes()

	if s.Static != nil {
		m.Handle("GET /", http.FileServerFS(s.Static))
	}
}

// StartProxy starts listening on port (or the configured port when 0) on
// all interfaces and remembers the port on success.
func (s *Server) StartProxy(port int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if port == 0 {
		port = s.cfg.Port
	}
	if port <= 0 || port > 65535 {
		return fmt.Errorf("invalid port %d", port)
	}
	if s.Proxy.Running() {
		if a, ok := s.Proxy.Addr().(*net.TCPAddr); ok && a.Port == port {
			return nil
		}
		_ = s.Proxy.Stop()
	}
	if err := s.Proxy.Start(fmt.Sprintf(":%d", port)); err != nil {
		s.startErr = friendlyListenError(port, err)
		return errors.New(s.startErr)
	}
	s.startErr = ""
	s.cfg.Port = port
	s.saveLocked()
	return nil
}

func friendlyListenError(port int, err error) string {
	msg := err.Error()
	if strings.Contains(msg, "address already in use") || strings.Contains(msg, "Only one usage") {
		return fmt.Sprintf("Port %d is already in use by another program. Choose a different port.", port)
	}
	if strings.Contains(msg, "permission denied") || strings.Contains(msg, "forbidden by its access permissions") {
		return fmt.Sprintf("Not allowed to listen on port %d. Try a port above 1024.", port)
	}
	return msg
}

func (s *Server) saveLocked() {
	if s.ConfigDir == "" {
		return
	}
	s.cfg.Proxy = s.Proxy.Settings()
	_ = config.Save(s.ConfigDir, s.cfg)
}

type statusResponse struct {
	Version         string            `json:"version"`
	Running         bool              `json:"running"`
	Port            int               `json:"port"`
	Error           string            `json:"error,omitempty"`
	Addresses       []netinfo.Address `json:"addresses"`
	Clients         []clientView      `json:"clients"`
	Settings        proxy.Settings    `json:"settings"`
	AutoPassthrough []string          `json:"autoPassthrough"`
	CA              caInfo            `json:"ca"`
	Desktop         bool              `json:"desktop"`
	UIURL           string            `json:"uiUrl"`
	Entries         int               `json:"entries"`
	Paused          bool              `json:"paused"`
	ConfigDir       string            `json:"configDir"`
	Update          *update.Status    `json:"update,omitempty"`
}

// clientView is a device plus its display name.
type clientView struct {
	proxy.ClientInfo
	Label string `json:"label,omitempty"`
	Name  string `json:"name"` // label, else device header, else IP
}

func (s *Server) clientViews() []clientView {
	s.mu.Lock()
	labels := s.cfg.DeviceLabels
	s.mu.Unlock()
	cs := s.Proxy.Clients()
	out := make([]clientView, 0, len(cs))
	for _, c := range cs {
		v := clientView{ClientInfo: c, Label: labels[c.ID]}
		switch {
		case v.Label != "":
			v.Name = v.Label
		case c.Device != "":
			v.Name = c.Device
		default:
			v.Name = c.IP
		}
		out = append(out, v)
	}
	return out
}

func (s *Server) handleLabel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	}
	if err := readJSON(r, &req); err != nil || strings.TrimSpace(req.ID) == "" {
		httpError(w, http.StatusBadRequest, errors.New("id required"))
		return
	}
	label := strings.TrimSpace(req.Label)
	if len(label) > 100 {
		label = label[:100]
	}
	s.mu.Lock()
	if s.cfg.DeviceLabels == nil {
		s.cfg.DeviceLabels = map[string]string{}
	}
	if label == "" {
		delete(s.cfg.DeviceLabels, req.ID)
	} else {
		s.cfg.DeviceLabels[req.ID] = label
	}
	s.saveLocked()
	s.mu.Unlock()
	writeJSON(w, map[string]string{"id": req.ID, "label": label})
}

type caInfo struct {
	Subject     string    `json:"subject"`
	Fingerprint string    `json:"fingerprint"`
	NotAfter    time.Time `json:"notAfter"`
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	port, startErr := s.cfg.Port, s.startErr
	s.mu.Unlock()
	running := s.Proxy.Running()
	if a, ok := s.Proxy.Addr().(*net.TCPAddr); ok && running {
		port = a.Port
	}
	cert := s.CA.Certificate()
	writeJSON(w, statusResponse{
		Version:         s.Version,
		Running:         running,
		Port:            port,
		Error:           startErr,
		Addresses:       netinfo.Addresses(),
		Clients:         s.clientViews(),
		Settings:        s.Proxy.Settings(),
		AutoPassthrough: nonNil(s.Proxy.AutoPassthroughHosts()),
		CA:              caInfo{Subject: cert.Subject.CommonName, Fingerprint: s.CA.Fingerprint(), NotAfter: cert.NotAfter},
		Desktop:         s.Desktop != nil,
		UIURL:           s.UIURL,
		Entries:         s.Store.Len(),
		Paused:          s.Store.Paused(),
		ConfigDir:       s.ConfigDir,
		Update:          s.updateStatus(),
	})
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (s *Server) handleStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Port int `json:"port"`
	}
	if err := readJSON(r, &req); err != nil {
		httpError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.StartProxy(req.Port); err != nil {
		httpError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	_ = s.Proxy.Stop()
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	var st proxy.Settings
	if err := readJSON(r, &st); err != nil {
		httpError(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Proxy.SetSettings(st); err != nil {
		httpError(w, http.StatusBadRequest, err)
		return
	}
	s.mu.Lock()
	s.saveLocked()
	s.mu.Unlock()
	writeJSON(w, s.Proxy.Settings())
}

func (s *Server) handlePause(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Paused bool `json:"paused"`
	}
	if err := readJSON(r, &req); err != nil {
		httpError(w, http.StatusBadRequest, err)
		return
	}
	s.Store.SetPaused(req.Paused)
	writeJSON(w, map[string]bool{"paused": req.Paused})
}

func (s *Server) handleEntries(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	epoch, _ := strconv.ParseUint(q.Get("epoch"), 10, 64)
	since, _ := strconv.ParseUint(q.Get("since"), 10, 64)
	writeJSON(w, s.Store.Since(epoch, since))
}

func (s *Server) entry(w http.ResponseWriter, r *http.Request) (*capture.Entry, bool) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil {
		httpError(w, http.StatusBadRequest, errors.New("bad id"))
		return nil, false
	}
	e, ok := s.Store.Get(id)
	if !ok {
		httpError(w, http.StatusNotFound, errors.New("entry not found (cleared or evicted)"))
		return nil, false
	}
	return e, true
}

// bodyInfo describes a body without its bytes (fetched separately).
type bodyInfo struct {
	Size         int64  `json:"size"`
	Captured     int    `json:"captured"`
	Truncated    bool   `json:"truncated"`
	DecodedSize  int    `json:"decodedSize"`
	Encoding     string `json:"encoding,omitempty"`
	DecodeError  string `json:"decodeError,omitempty"`
	MimeType     string `json:"mimeType"`
	IsText       bool   `json:"isText"`
	Charset      string `json:"charset,omitempty"`
	ResourceType string `json:"resourceType"`
}

type formPart struct {
	Name        string `json:"name"`
	FileName    string `json:"fileName,omitempty"`
	ContentType string `json:"contentType,omitempty"`
	Size        int    `json:"size"`
	Value       string `json:"value,omitempty"`
}

type entryDetail struct {
	*capture.Entry
	ReqHeaderList  []export.HARNameValue `json:"reqHeaderList"`
	RespHeaderList []export.HARNameValue `json:"respHeaderList"`
	Query          []export.HARNameValue `json:"query"`
	ReqCookies     []export.HARCookie    `json:"reqCookies"`
	RespCookies    []export.HARCookie    `json:"respCookies"`
	ReqBodyInfo    bodyInfo              `json:"reqBodyInfo"`
	RespBodyInfo   bodyInfo              `json:"respBodyInfo"`
	FormParts      []formPart            `json:"formParts,omitempty"`
	Summary        capture.Summary       `json:"summary"`
}

func describeBody(h http.Header, b capture.Body, kind capture.Kind, path string) (bodyInfo, []byte) {
	enc := h.Get("Content-Encoding")
	decoded, err := decode.Body(enc, b.Data)
	mt := capture.MimeType(h)
	info := bodyInfo{
		Size: b.Size, Captured: len(b.Data), Truncated: b.Truncated,
		DecodedSize: len(decoded), Encoding: enc, MimeType: mt,
		ResourceType: capture.ResourceType(kind, mt, path),
	}
	if err != nil {
		info.DecodeError = err.Error()
	}
	if _, params, err := mime.ParseMediaType(h.Get("Content-Type")); err == nil {
		info.Charset = params["charset"]
	}
	info.IsText = isTextual(mt, decoded)
	return info, decoded
}

func isTextual(mt string, data []byte) bool {
	switch {
	case strings.HasPrefix(mt, "text/"), strings.Contains(mt, "json"), strings.Contains(mt, "xml"),
		strings.Contains(mt, "javascript"), mt == "application/x-www-form-urlencoded",
		strings.Contains(mt, "graphql"), strings.HasSuffix(mt, "+yaml"), mt == "application/yaml":
		return true
	case strings.HasPrefix(mt, "image/svg"):
		return true
	case strings.HasPrefix(mt, "image/"), strings.HasPrefix(mt, "audio/"), strings.HasPrefix(mt, "video/"),
		strings.HasPrefix(mt, "font/"), mt == "application/octet-stream", mt == "application/pdf",
		strings.Contains(mt, "protobuf"), mt == "application/zip":
		return false
	}
	if len(data) == 0 {
		return true
	}
	sample := data
	if len(sample) > 2048 {
		sample = sample[:2048]
		// Do not let a cut multi-byte rune make valid UTF-8 look binary.
		for i := 0; i < 3 && !utf8.Valid(sample); i++ {
			sample = sample[:len(sample)-1]
		}
	}
	return utf8.Valid(sample) && !strings.ContainsRune(string(sample), 0)
}

func (s *Server) handleEntry(w http.ResponseWriter, r *http.Request) {
	e, ok := s.entry(w, r)
	if !ok {
		return
	}
	d := entryDetail{
		Entry:          e,
		ReqHeaderList:  export.NameValues(e.ReqHeaders),
		RespHeaderList: export.NameValues(e.RespHeaders),
		Query:          export.QueryParams(e.URL),
		ReqCookies:     export.RequestCookies(e.ReqHeaders),
		RespCookies:    export.ResponseCookies(e.RespHeaders),
		Summary:        e.Summarize(),
	}
	var reqDecoded []byte
	d.ReqBodyInfo, reqDecoded = describeBody(e.ReqHeaders, e.ReqBody, capture.KindHTTP, "")
	d.RespBodyInfo, _ = describeBody(e.RespHeaders, e.RespBody, e.Kind, e.Path)
	if d.ReqBodyInfo.MimeType == "multipart/form-data" {
		d.FormParts = parseMultipart(e.ReqHeaders.Get("Content-Type"), reqDecoded)
	}
	writeJSON(w, d)
}

func parseMultipart(contentType string, body []byte) []formPart {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil || params["boundary"] == "" {
		return nil
	}
	mr := multipart.NewReader(strings.NewReader(string(body)), params["boundary"])
	var parts []formPart
	for {
		p, err := mr.NextPart()
		if err != nil {
			break
		}
		data, _ := io.ReadAll(io.LimitReader(p, 1<<20))
		fp := formPart{Name: p.FormName(), FileName: p.FileName(), ContentType: p.Header.Get("Content-Type"), Size: len(data)}
		if fp.FileName == "" && utf8.Valid(data) && len(data) <= 64<<10 {
			fp.Value = string(data)
		}
		parts = append(parts, fp)
		p.Close()
	}
	return parts
}

// handleBody returns raw (or decoded, the default) body bytes.
// The response is sandboxed so captured HTML/JS can never run in the UI origin.
func (s *Server) handleBody(w http.ResponseWriter, r *http.Request) {
	e, ok := s.entry(w, r)
	if !ok {
		return
	}
	var h http.Header
	var b capture.Body
	switch r.PathValue("which") {
	case "req", "request":
		h, b = e.ReqHeaders, e.ReqBody
	case "res", "resp", "response":
		h, b = e.RespHeaders, e.RespBody
	default:
		httpError(w, http.StatusBadRequest, errors.New("which must be req or res"))
		return
	}
	data := b.Data
	if r.URL.Query().Get("raw") != "1" {
		dec, err := decode.Body(h.Get("Content-Encoding"), b.Data)
		if err != nil {
			w.Header().Set("X-Decode-Error", strings.ReplaceAll(err.Error(), "\n", " "))
		}
		data = dec
	}
	ct := h.Get("Content-Type")
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("X-Body-Size", strconv.FormatInt(b.Size, 10))
	w.Header().Set("X-Body-Truncated", strconv.FormatBool(b.Truncated))
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", bodyFileName(e, r.PathValue("which"))))
	}
	_, _ = w.Write(data)
}

func bodyFileName(e *capture.Entry, which string) string {
	name := e.Path
	if i := strings.IndexAny(name, "?#"); i >= 0 {
		name = name[:i]
	}
	name = name[strings.LastIndexByte(name, '/')+1:]
	if name == "" {
		name = "body"
	}
	return fmt.Sprintf("%d-%s-%s", e.ID, which, name)
}

func (s *Server) handleBodySave(w http.ResponseWriter, r *http.Request) {
	e, ok := s.entry(w, r)
	if !ok {
		return
	}
	h, b := e.RespHeaders, e.RespBody
	if w := r.PathValue("which"); w == "req" || w == "request" {
		h, b = e.ReqHeaders, e.ReqBody
	}
	data, _ := decode.Body(h.Get("Content-Encoding"), b.Data)
	s.saveViaDesktop(w, "Save body", bodyFileName(e, r.PathValue("which")), data)
}

func (s *Server) handleCurl(w http.ResponseWriter, r *http.Request) {
	e, ok := s.entry(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, export.Curl(e))
}

func parseIDs(v string) []uint64 {
	var ids []uint64
	for _, p := range strings.Split(v, ",") {
		if id, err := strconv.ParseUint(strings.TrimSpace(p), 10, 64); err == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

func (s *Server) harBytes(ids []uint64) ([]byte, error) {
	return json.MarshalIndent(export.BuildHAR(s.Store.Snapshot(ids), s.Version), "", "  ")
}

func harName() string {
	return "proxy-interceptor-" + time.Now().Format("2006-01-02-150405") + ".har"
}

func (s *Server) handleHAR(w http.ResponseWriter, r *http.Request) {
	b, err := s.harBytes(parseIDs(r.URL.Query().Get("ids")))
	if err != nil {
		httpError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", harName()))
	_, _ = w.Write(b)
}

func (s *Server) handleHARSave(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []uint64 `json:"ids"`
	}
	if err := readJSON(r, &req); err != nil {
		httpError(w, http.StatusBadRequest, err)
		return
	}
	b, err := s.harBytes(req.IDs)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err)
		return
	}
	s.saveViaDesktop(w, "Export HAR", harName(), b)
}

func (s *Server) saveViaDesktop(w http.ResponseWriter, title, name string, data []byte) {
	if s.Desktop == nil {
		httpError(w, http.StatusNotImplemented, errors.New("not running in desktop mode"))
		return
	}
	path, err := s.Desktop.SaveFile(title, name, data)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, map[string]string{"path": path})
}

func (s *Server) handleCAPem(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/x-pem-file")
	w.Header().Set("Content-Disposition", `attachment; filename="proxy-interceptor-ca.pem"`)
	_, _ = w.Write(s.CA.CertPEM())
}

func (s *Server) handleCADer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/x-x509-ca-cert")
	w.Header().Set("Content-Disposition", `attachment; filename="proxy-interceptor-ca.crt"`)
	_, _ = w.Write(s.CA.CertDER())
}

func (s *Server) handleCASave(w http.ResponseWriter, r *http.Request) {
	s.saveViaDesktop(w, "Save CA certificate", "proxy-interceptor-ca.pem", s.CA.CertPEM())
}

func (s *Server) handleClipboard(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &req); err != nil {
		httpError(w, http.StatusBadRequest, err)
		return
	}
	if s.Desktop == nil {
		httpError(w, http.StatusNotImplemented, errors.New("not running in desktop mode"))
		return
	}
	if err := s.Desktop.SetClipboard(req.Text); err != nil {
		httpError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleOpen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL string `json:"url"`
	}
	if err := readJSON(r, &req); err != nil {
		httpError(w, http.StatusBadRequest, err)
		return
	}
	u, err := url.Parse(req.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		httpError(w, http.StatusBadRequest, errors.New("only http(s) URLs can be opened"))
		return
	}
	if s.Desktop == nil {
		httpError(w, http.StatusNotImplemented, errors.New("not running in desktop mode"))
		return
	}
	if err := s.Desktop.OpenURL(req.URL); err != nil {
		httpError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleQR(w http.ResponseWriter, r *http.Request) {
	text := r.URL.Query().Get("text")
	if text == "" || len(text) > 1024 {
		httpError(w, http.StatusBadRequest, errors.New("text required (max 1024 chars)"))
		return
	}
	size, _ := strconv.Atoi(r.URL.Query().Get("size"))
	if size < 64 || size > 1024 {
		size = 256
	}
	png, err := qrcode.Encode(text, qrcode.Medium, size)
	if err != nil {
		httpError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(png)
}

func readJSON(r *http.Request, v any) error {
	if r.Body == nil {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil
	}
	return json.Unmarshal(b, v)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func httpError(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}
