//go:build e2e

// Package e2e runs a real Dart/Dio client (test/dart_client) through the
// proxy. Run with: go test -tags e2e ./internal/e2e/ (needs `dart` on PATH and
// `dart pub get` in test/dart_client).
package e2e

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/kedarkarkee/proxy_interceptor/internal/ca"
	"github.com/kedarkarkee/proxy_interceptor/internal/capture"
	"github.com/kedarkarkee/proxy_interceptor/internal/proxy"
)

func upstreamMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/users", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"users":[{"id":1},{"id":2},{"id":3}]}`)
	})
	mux.HandleFunc("POST /api/login", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"token": "tok-" + in["user"]})
	})
	mux.HandleFunc("POST /upload", func(w http.ResponseWriter, r *http.Request) {
		r.ParseMultipartForm(1 << 20)
		_, fh, _ := r.FormFile("file")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"received": fh.Filename})
	})
	mux.HandleFunc("GET /gzip", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		io.WriteString(gz, `{"compressed":true}`)
		gz.Close()
	})
	mux.HandleFunc("PUT /plain", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("got: " + string(b)))
	})
	up := websocket.Upgrader{}
	mux.HandleFunc("GET /ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		mt, msg, err := c.ReadMessage()
		if err != nil {
			return
		}
		c.WriteMessage(mt, append([]byte("pong: "), msg...))
		c.ReadMessage() // wait for close
	})
	return mux
}

func TestDartDioClient(t *testing.T) {
	dart, err := exec.LookPath("dart")
	if err != nil {
		t.Skip("dart not on PATH")
	}
	_, file, _, _ := runtime.Caller(0)
	clientDir := filepath.Join(filepath.Dir(file), "..", "..", "test", "dart_client")

	tlsUp := httptest.NewTLSServer(upstreamMux())
	defer tlsUp.Close()
	plainUp := httptest.NewServer(upstreamMux())
	defer plainUp.Close()

	authority, _ := ca.New()
	store := capture.NewStore(capture.Limits{})
	s := proxy.DefaultSettings()
	s.UpstreamInsecure = true
	p, err := proxy.New(store, authority, s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer p.Stop()

	cmd := exec.Command(dart, "run", "bin/e2e.dart")
	cmd.Dir = clientDir
	cmd.Env = append(cmd.Environ(),
		"QA_PROXY="+p.Addr().String(),
		"UPSTREAM="+tlsUp.URL,
		"UPSTREAM_HTTP="+plainUp.URL,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("dart client failed: %v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	var res map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &res); err != nil {
		t.Fatalf("bad dart output: %s", out)
	}
	want := map[string]any{"users": 3.0, "login": "tok-qa", "upload": "me.png", "gzip": true,
		"missing": 404.0, "plain": "got: hello plain", "ws": "pong: ping from dart"}
	for k, v := range want {
		if res[k] != v {
			t.Errorf("dart result %s = %v, want %v", k, res[k], v)
		}
	}

	// Wait for the websocket entry to be finalised.
	deadline := time.Now().Add(5 * time.Second)
	var entries []*capture.Entry
	for time.Now().Before(deadline) {
		entries = store.Snapshot(nil)
		pending := 0
		for _, e := range entries {
			if e.State == capture.StatePending {
				pending++
			}
		}
		if len(entries) >= 7 && pending == 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	byPath := map[string]*capture.Entry{}
	for _, e := range entries {
		key := e.Method + " " + strings.SplitN(e.Path, "?", 2)[0]
		byPath[key] = e
		t.Logf("%-4s %-6s %3d %-9s decrypted=%-5v %s", e.Kind[:4], e.Method, e.Status, e.State, e.Intercepted, e.URL)
	}
	check := func(key string, fn func(e *capture.Entry) bool, what string) {
		t.Helper()
		e := byPath[key]
		if e == nil {
			t.Errorf("%s: not captured", key)
			return
		}
		if !fn(e) {
			t.Errorf("%s: %s (entry: status=%d state=%s err=%q)", key, what, e.Status, e.State, e.Error)
		}
	}
	check("GET /api/users", func(e *capture.Entry) bool {
		return e.Intercepted && e.Status == 200 && strings.Contains(e.URL, "q=a+b") &&
			e.ReqHeaders.Get("Authorization") == "Bearer t0k" && strings.HasPrefix(e.ReqHeaders.Get("User-Agent"), "Dart/")
	}, "decrypted GET with query + headers")
	check("POST /api/login", func(e *capture.Entry) bool {
		return strings.Contains(string(e.ReqBody.Data), `"password":"secret"`) && strings.Contains(string(e.RespBody.Data), "tok-qa")
	}, "JSON request/response bodies")
	check("POST /upload", func(e *capture.Entry) bool {
		return strings.HasPrefix(e.ReqHeaders.Get("Content-Type"), "multipart/form-data") && strings.Contains(string(e.ReqBody.Data), "fake-png-bytes")
	}, "multipart body")
	check("GET /gzip", func(e *capture.Entry) bool { return e.RespHeaders.Get("Content-Encoding") == "gzip" }, "gzip response")
	check("GET /missing", func(e *capture.Entry) bool { return e.Status == 404 }, "404 status")
	check("PUT /plain", func(e *capture.Entry) bool {
		return !e.Intercepted && e.Scheme == "http" && string(e.ReqBody.Data) == "hello plain"
	}, "plain HTTP PUT")
	const device = "Pixel 7 | Android 15 | v2.3.1 (412)"
	for key, e := range byPath {
		if key == "GET /ws" {
			// dart:io WebSocket does not go through Dio, so no header: inferred by IP.
			if e.Device != device || !e.DeviceInferred {
				t.Errorf("websocket device = %q inferred=%v", e.Device, e.DeviceInferred)
			}
		} else if e.Device != device || e.DeviceInferred {
			t.Errorf("%s device = %q inferred=%v", key, e.Device, e.DeviceInferred)
		}
	}
	if cs := p.Clients(); len(cs) != 1 || cs[0].ID != device {
		t.Errorf("expected exactly one device, got %+v", cs)
	}
	check("GET /ws", func(e *capture.Entry) bool {
		if e.Kind != capture.KindWebSocket || e.Status != 101 {
			return false
		}
		var sent, recv bool
		for _, m := range e.WSMessages {
			sent = sent || (m.FromClient && string(m.Data) == "ping from dart")
			recv = recv || (!m.FromClient && string(m.Data) == "pong: ping from dart")
		}
		return sent && recv
	}, "websocket frames both directions")
}
