// Package proxy implements the intercepting HTTP(S) forward proxy.
//
// Plain HTTP requests arrive in absolute form ("GET http://host/x") and are
// forwarded directly. HTTPS arrives as CONNECT; the proxy answers 200, then
// terminates TLS itself with a leaf certificate minted by the local CA, reads
// the decrypted HTTP/1.1 requests, and forwards them upstream over a fresh TLS
// connection. Every exchange is recorded in a capture.Store.
package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"proxyinterceptor/internal/ca"
	"proxyinterceptor/internal/capture"
)

// Settings are the runtime-tunable proxy options.
type Settings struct {
	// MaxBodyBytes caps how much of each request/response body is kept.
	MaxBodyBytes int64 `json:"maxBodyBytes"`
	// InterceptTLS decrypts HTTPS. When false every CONNECT is tunnelled.
	InterceptTLS bool `json:"interceptTLS"`
	// UpstreamInsecure skips certificate verification towards real servers
	// (useful for dev servers with self-signed certificates).
	UpstreamInsecure bool `json:"upstreamInsecure"`
	// PassthroughHosts are tunnelled without decryption. Entries are exact
	// hostnames or "*.example.com" wildcards.
	PassthroughHosts []string `json:"passthroughHosts"`
	// AllowedClients restricts which client IPs may use the proxy. Entries are
	// IPs or CIDRs. Empty allows everyone.
	AllowedClients []string `json:"allowedClients"`
	// AutoPassthrough tunnels hosts whose TLS handshake with the client
	// failed once (usually certificate pinning), so the app keeps working.
	AutoPassthrough bool `json:"autoPassthrough"`
}

// DefaultSettings returns sensible defaults.
func DefaultSettings() Settings {
	return Settings{
		MaxBodyBytes:    10 << 20,
		InterceptTLS:    true,
		AutoPassthrough: true,
	}
}

// Validate normalises settings and reports invalid client filters.
func (s *Settings) Validate() error {
	if s.MaxBodyBytes <= 0 {
		s.MaxBodyBytes = DefaultSettings().MaxBodyBytes
	}
	clean := func(in []string) []string {
		out := []string{}
		for _, v := range in {
			if v = strings.TrimSpace(v); v != "" {
				out = append(out, v)
			}
		}
		return out
	}
	s.PassthroughHosts = clean(s.PassthroughHosts)
	s.AllowedClients = clean(s.AllowedClients)
	_, err := parseClientFilter(s.AllowedClients)
	return err
}

type compiledSettings struct {
	Settings
	allowed []netip.Prefix
}

func parseClientFilter(list []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, v := range list {
		if strings.Contains(v, "/") {
			p, err := netip.ParsePrefix(v)
			if err != nil {
				return nil, fmt.Errorf("invalid client filter %q: %w", v, err)
			}
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(v)
		if err != nil {
			return nil, fmt.Errorf("invalid client filter %q: %w", v, err)
		}
		out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
	}
	return out, nil
}

// ClientInfo describes a device that has used the proxy.
type ClientInfo struct {
	IP        string    `json:"ip"`
	FirstSeen time.Time `json:"firstSeen"`
	LastSeen  time.Time `json:"lastSeen"`
	Requests  int64     `json:"requests"`
	UserAgent string    `json:"userAgent"`
}

// Proxy is the intercepting proxy. Create with New, then Start/Stop as often
// as needed.
type Proxy struct {
	store *capture.Store
	ca    *ca.CA
	log   *slog.Logger

	settings atomic.Pointer[compiledSettings]

	secureTransport   *http.Transport
	insecureTransport *http.Transport
	handler           http.Handler // forwarding reverse proxy

	autoPass sync.Map // hostname -> struct{}

	clientsMu sync.Mutex
	clients   map[string]*ClientInfo

	// LocalHandler serves requests addressed to the proxy itself (e.g. a
	// browser opening http://<proxy-ip>:<port>/). Optional.
	LocalHandler http.Handler

	mu  sync.Mutex
	run *run
}

// run is the state of one Start..Stop cycle.
type run struct {
	ln       net.Listener
	srv      *http.Server
	mitmLn   *chanListener
	mitmSrv  *http.Server
	port     int
	localIPs map[netip.Addr]bool

	connsMu sync.Mutex
	conns   map[net.Conn]struct{} // hijacked connections, closed on Stop
}

// New creates a proxy recording into store and signing with authority.
func New(store *capture.Store, authority *ca.CA, s Settings, log *slog.Logger) (*Proxy, error) {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	p := &Proxy{store: store, ca: authority, log: log, clients: map[string]*ClientInfo{}}
	if err := p.SetSettings(s); err != nil {
		return nil, err
	}
	p.secureTransport = newTransport(false)
	p.insecureTransport = newTransport(true)
	p.handler = p.newReverseProxy()
	return p, nil
}

// SetSettings replaces the runtime settings.
func (p *Proxy) SetSettings(s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	allowed, _ := parseClientFilter(s.AllowedClients)
	s.PassthroughHosts = slices.Clone(s.PassthroughHosts)
	s.AllowedClients = slices.Clone(s.AllowedClients)
	p.settings.Store(&compiledSettings{Settings: s, allowed: allowed})
	return nil
}

// Settings returns the current settings.
func (p *Proxy) Settings() Settings {
	s := p.settings.Load().Settings
	s.PassthroughHosts = slices.Clone(s.PassthroughHosts)
	s.AllowedClients = slices.Clone(s.AllowedClients)
	return s
}

// AutoPassthroughHosts lists hosts that were automatically switched to
// tunnelling after a failed TLS handshake.
func (p *Proxy) AutoPassthroughHosts() []string {
	var out []string
	p.autoPass.Range(func(k, _ any) bool { out = append(out, k.(string)); return true })
	sort.Strings(out)
	return out
}

// ResetAutoPassthrough forgets automatically tunnelled hosts.
func (p *Proxy) ResetAutoPassthrough() { p.autoPass.Clear() }

// Start listens on addr (e.g. ":8888" or "0.0.0.0:8888").
func (p *Proxy) Start(addr string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.run != nil {
		return errors.New("proxy already running")
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	r := &run{
		ln:       ln,
		port:     ln.Addr().(*net.TCPAddr).Port,
		localIPs: localIPs(),
		conns:    map[net.Conn]struct{}{},
		mitmLn:   newChanListener(ln.Addr()),
	}
	errLog := slog.NewLogLogger(p.log.Handler(), slog.LevelDebug)
	r.srv = &http.Server{
		Handler:           http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { p.serveProxy(r, w, req) }),
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          errLog,
	}
	r.mitmSrv = &http.Server{
		Handler:           http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { p.serveMITM(r, w, req) }),
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          errLog,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if mc, ok := c.(*mitmConn); ok {
				return context.WithValue(ctx, mitmKey{}, mc)
			}
			return ctx
		},
	}
	go func() { _ = r.srv.Serve(ln) }()
	go func() { _ = r.mitmSrv.Serve(r.mitmLn) }()
	p.run = r
	p.log.Info("proxy started", "addr", ln.Addr().String())
	return nil
}

// Stop closes the listener and every connection, including tunnels.
func (p *Proxy) Stop() error {
	p.mu.Lock()
	r := p.run
	p.run = nil
	p.mu.Unlock()
	if r == nil {
		return nil
	}
	err := r.srv.Close()
	_ = r.mitmSrv.Close()
	r.connsMu.Lock()
	for c := range r.conns {
		_ = c.Close()
	}
	r.conns = map[net.Conn]struct{}{}
	r.connsMu.Unlock()
	p.secureTransport.CloseIdleConnections()
	p.insecureTransport.CloseIdleConnections()
	p.log.Info("proxy stopped")
	return err
}

// Running reports whether the proxy is listening.
func (p *Proxy) Running() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.run != nil
}

// Addr returns the listening address, or nil when stopped.
func (p *Proxy) Addr() net.Addr {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.run == nil {
		return nil
	}
	return p.run.ln.Addr()
}

// Clients returns the devices that have used the proxy, most recent first.
func (p *Proxy) Clients() []ClientInfo {
	p.clientsMu.Lock()
	defer p.clientsMu.Unlock()
	out := make([]ClientInfo, 0, len(p.clients))
	for _, c := range p.clients {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })
	return out
}

// ClearClients forgets the client list.
func (p *Proxy) ClearClients() {
	p.clientsMu.Lock()
	p.clients = map[string]*ClientInfo{}
	p.clientsMu.Unlock()
}

func (p *Proxy) noteClient(remoteAddr, ua string) {
	ip := hostOnly(remoteAddr)
	now := time.Now()
	p.clientsMu.Lock()
	defer p.clientsMu.Unlock()
	c, ok := p.clients[ip]
	if !ok {
		c = &ClientInfo{IP: ip, FirstSeen: now}
		p.clients[ip] = c
	}
	c.LastSeen = now
	c.Requests++
	if ua != "" {
		c.UserAgent = ua
	}
}

func (p *Proxy) clientAllowed(remoteAddr string) bool {
	s := p.settings.Load()
	if len(s.allowed) == 0 {
		return true
	}
	a, err := netip.ParseAddr(hostOnly(remoteAddr))
	if err != nil {
		return false
	}
	a = a.Unmap()
	for _, pfx := range s.allowed {
		if pfx.Contains(a) {
			return true
		}
	}
	return false
}

func (p *Proxy) isPassthrough(host string) bool {
	host = strings.ToLower(host)
	if _, ok := p.autoPass.Load(host); ok {
		return true
	}
	for _, pat := range p.settings.Load().PassthroughHosts {
		pat = strings.ToLower(pat)
		if pat == host {
			return true
		}
		if suf, ok := strings.CutPrefix(pat, "*."); ok && (host == suf || strings.HasSuffix(host, "."+suf)) {
			return true
		}
	}
	return false
}

// serveProxy handles every request arriving on the proxy port.
func (p *Proxy) serveProxy(r *run, w http.ResponseWriter, req *http.Request) {
	if !p.clientAllowed(req.RemoteAddr) {
		http.Error(w, "Proxy Interceptor: this client is not in the allowed list", http.StatusForbidden)
		return
	}
	if req.Method == http.MethodConnect {
		if r.isSelf(req.Host) {
			http.Error(w, "Proxy Interceptor: refusing to CONNECT to itself", http.StatusBadRequest)
			return
		}
		p.noteClient(req.RemoteAddr, req.UserAgent())
		p.handleConnect(r, w, req)
		return
	}
	if !req.URL.IsAbs() || r.isSelf(req.URL.Host) {
		p.serveLocal(w, req)
		return
	}
	p.noteClient(req.RemoteAddr, req.UserAgent())
	p.forward(w, req, req.URL.Scheme, req.URL.Host, false)
}

func (p *Proxy) serveLocal(w http.ResponseWriter, req *http.Request) {
	if p.LocalHandler != nil {
		p.LocalHandler.ServeHTTP(w, req)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintln(w, "Proxy Interceptor is running. Configure this address as an HTTP proxy.")
}

func (r *run) isSelf(hostport string) bool {
	host, portStr, err := net.SplitHostPort(hostport)
	if err != nil {
		host, portStr = hostport, "80"
	}
	port, _ := strconv.Atoi(portStr)
	if port != r.port {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	a, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return false
	}
	return a.IsLoopback() || a.IsUnspecified() || r.localIPs[a.Unmap()]
}

func (r *run) track(c net.Conn) {
	r.connsMu.Lock()
	r.conns[c] = struct{}{}
	r.connsMu.Unlock()
}

func (r *run) untrack(c net.Conn) {
	r.connsMu.Lock()
	delete(r.conns, c)
	r.connsMu.Unlock()
}

func localIPs() map[netip.Addr]bool {
	out := map[netip.Addr]bool{}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok {
			if ad, ok := netip.AddrFromSlice(ipn.IP); ok {
				out[ad.Unmap()] = true
			}
		}
	}
	return out
}

func hostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return hostport
}
