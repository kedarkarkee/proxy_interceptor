package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kedarkarkee/proxy_interceptor/internal/capture"
)

type mitmKey struct{}

// mitmConn is a client connection, already past CONNECT (and TLS, for https),
// that is handed to the internal HTTP server.
type mitmConn struct {
	net.Conn
	scheme string // "https" (decrypted) or "http" (plain HTTP inside a tunnel)
	target string // host:port from the CONNECT line
	once   sync.Once
	onDone func()
}

func (c *mitmConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() {
		if c.onDone != nil {
			c.onDone()
		}
	})
	return err
}

// bufConn replays bytes already buffered by the HTTP server's reader.
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufConn) Read(b []byte) (int, error) { return c.r.Read(b) }

// chanListener is a net.Listener fed by handleConnect.
type chanListener struct {
	addr net.Addr
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func newChanListener(addr net.Addr) *chanListener {
	return &chanListener{addr: addr, ch: make(chan net.Conn), done: make(chan struct{})}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) push(c net.Conn) bool {
	select {
	case l.ch <- c:
		return true
	case <-l.done:
		return false
	}
}

func (l *chanListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *chanListener) Addr() net.Addr { return l.addr }

func (p *Proxy) handleConnect(r *run, w http.ResponseWriter, req *http.Request) {
	target := req.Host
	if _, _, err := net.SplitHostPort(target); err != nil {
		target = net.JoinHostPort(strings.Trim(target, "[]"), "443")
	}
	host := hostOnly(target)

	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}
	raw, brw, err := hj.Hijack()
	if err != nil {
		return
	}
	r.track(raw)
	if _, err := raw.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		r.untrack(raw)
		raw.Close()
		return
	}
	conn := &bufConn{Conn: raw, r: brw.Reader}
	clientAddr := req.RemoteAddr
	s := p.settings.Load()

	if !s.InterceptTLS || p.isPassthrough(host) {
		reason := "passthrough host"
		if !s.InterceptTLS {
			reason = "HTTPS interception disabled"
		}
		go p.tunnel(r, conn, target, clientAddr, reason)
		return
	}

	go func() {
		// Peek to see what the client speaks inside the tunnel.
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		first, err := conn.r.Peek(1)
		_ = conn.SetReadDeadline(time.Time{})
		if err != nil {
			if isTimeout(err) {
				// Server-speaks-first protocol: just tunnel it.
				p.tunnel(r, conn, target, clientAddr, "client sent nothing")
				return
			}
			r.untrack(raw)
			raw.Close()
			return
		}
		switch {
		case first[0] == 0x16: // TLS handshake record
			tlsConn := tls.Server(conn, p.ca.ServerConfig(host))
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			err := tlsConn.HandshakeContext(ctx)
			cancel()
			if err != nil {
				p.recordHandshakeFailure(target, host, clientAddr, err)
				r.untrack(raw)
				raw.Close()
				return
			}
			mc := &mitmConn{Conn: tlsConn, scheme: "https", target: target, onDone: func() { r.untrack(raw) }}
			if !r.mitmLn.push(mc) {
				mc.Close()
			}
		case looksLikeHTTP(first[0]):
			mc := &mitmConn{Conn: conn, scheme: "http", target: target, onDone: func() { r.untrack(raw) }}
			if !r.mitmLn.push(mc) {
				mc.Close()
			}
		default:
			p.tunnel(r, conn, target, clientAddr, "unknown protocol")
		}
	}()
}

func looksLikeHTTP(b byte) bool { return b >= 'A' && b <= 'Z' }

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout() || errors.Is(err, os.ErrDeadlineExceeded)
}

func (p *Proxy) recordHandshakeFailure(target, host, clientAddr string, err error) {
	msg := "TLS handshake with client failed: " + err.Error()
	silentClose := errors.Is(err, io.EOF) || strings.Contains(err.Error(), "connection reset")
	if strings.Contains(err.Error(), "bad certificate") || strings.Contains(err.Error(), "unknown certificate") ||
		strings.Contains(err.Error(), "certificate unknown") || silentClose {
		msg += ". The client rejected the proxy certificate (not trusted, or certificate pinning)."
	}
	if p.settings.Load().AutoPassthrough && !strings.Contains(err.Error(), "timeout") {
		p.autoPass.Store(strings.ToLower(host), struct{}{})
		msg += " Future connections to this host will be tunnelled without decryption."
	}
	now := time.Now()
	dev := p.devices.identify(clientAddr, "", "")
	p.store.Add(&capture.Entry{
		Kind:           capture.KindTunnel,
		State:          capture.StateError,
		Device:         dev.device,
		DeviceInferred: dev.inferred,
		ClientAddr:     clientAddr,
		StartedAt:      now,
		EndedAt:        now,
		Method:         "CONNECT",
		URL:            target,
		Scheme:         "https",
		Host:           target,
		Timings:        capture.NoTimings(),
		Error:          msg,
	})
}

// tunnel splices client and upstream without decrypting, recording byte
// counts.
func (p *Proxy) tunnel(r *run, client *bufConn, target, clientAddr, reason string) {
	defer r.untrack(client.Conn)
	defer client.Close()
	start := time.Now()
	dev := p.devices.identify(clientAddr, "", "")
	id := p.store.Add(&capture.Entry{
		Kind:           capture.KindTunnel,
		Device:         dev.device,
		DeviceInferred: dev.inferred,
		ClientAddr:     clientAddr,
		StartedAt:      start,
		Method:         "CONNECT",
		URL:            target,
		Scheme:         "tunnel",
		Host:           target,
		StatusText:     reason,
		Timings:        capture.NoTimings(),
	})
	d := net.Dialer{Timeout: 15 * time.Second}
	up, err := d.Dial("tcp", target)
	if err != nil {
		p.store.Update(id, func(e *capture.Entry) {
			e.State = capture.StateError
			e.Error = "could not connect upstream: " + err.Error()
			e.EndedAt = time.Now()
		})
		return
	}
	r.track(up)
	defer r.untrack(up)
	defer up.Close()
	connected := time.Now()
	p.store.Update(id, func(e *capture.Entry) {
		e.Status = 200
		e.RemoteAddr = up.RemoteAddr().String()
		e.Timings.Connect = since(start, connected)
	})

	var upBytes, downBytes atomic.Int64
	done := make(chan struct{}, 2)
	go func() { copyCount(up, client, &upBytes); closeWrite(up); done <- struct{}{} }()
	go func() { copyCount(client, up, &downBytes); closeWrite(client.Conn); done <- struct{}{} }()

	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	finished := 0
	for finished < 2 {
		select {
		case <-done:
			finished++
			if finished == 1 {
				// Give the other direction a moment, then tear down.
				go func() {
					time.Sleep(5 * time.Second)
					up.Close()
					client.Close()
				}()
			}
		case <-tick.C:
			u, dn := upBytes.Load(), downBytes.Load()
			p.store.Update(id, func(e *capture.Entry) { e.BytesUp, e.BytesDown = u, dn })
		}
	}
	end := time.Now()
	p.store.Update(id, func(e *capture.Entry) {
		e.BytesUp, e.BytesDown = upBytes.Load(), downBytes.Load()
		e.EndedAt = end
		e.State = capture.StateComplete
		e.Timings.Total = since(start, end)
	})
}

func copyCount(dst io.Writer, src io.Reader, n *atomic.Int64) {
	buf := make([]byte, 32*1024)
	for {
		k, err := src.Read(buf)
		if k > 0 {
			n.Add(int64(k))
			if _, werr := dst.Write(buf[:k]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

// serveMITM handles a request read from a decrypted (or plain) CONNECT tunnel.
func (p *Proxy) serveMITM(_ *run, w http.ResponseWriter, req *http.Request) {
	mc, _ := req.Context().Value(mitmKey{}).(*mitmConn)
	if mc == nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	p.forward(w, req, mc.scheme, mc.target, mc.scheme == "https")
}
