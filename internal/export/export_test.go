package export

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/kedarkarkee/proxy_interceptor/internal/capture"
)

func sampleEntry() *capture.Entry {
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	io.WriteString(w, `{"ok":true}`)
	w.Close()
	return &capture.Entry{
		ID: 7, Kind: capture.KindHTTP, State: capture.StateComplete,
		StartedAt: time.Date(2026, 1, 2, 3, 4, 5, 6e6, time.UTC),
		Method:    "POST", URL: "https://api.example.com/v1/items?q=a%20b&x=1", Proto: "HTTP/1.1",
		ReqHeaders: http.Header{
			"Content-Type":    {"application/json"},
			"Cookie":          {"sid=abc; theme=dark"},
			"Accept-Encoding": {"gzip"},
			"Host":            {"api.example.com"},
		},
		ReqBody:     capture.Body{Data: []byte(`{"name":"it's"}`), Size: 15},
		Status:      201,
		StatusText:  "Created",
		RespProto:   "HTTP/2.0",
		RespHeaders: http.Header{"Content-Type": {"application/json"}, "Content-Encoding": {"gzip"}, "Set-Cookie": {"sid=new; Path=/; HttpOnly; Secure"}},
		RespBody:    capture.Body{Data: gz.Bytes(), Size: int64(gz.Len())},
		Timings:     capture.Timings{DNS: 1, Connect: 2, TLS: 3, Send: 0.5, Wait: 10, Receive: 1, Total: 18},
		RemoteAddr:  "93.184.216.34:443",
	}
}

func TestHAR(t *testing.T) {
	h := BuildHAR([]*capture.Entry{sampleEntry()}, "test")
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	var back HAR
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	e := back.Log.Entries[0]
	if e.StartedDateTime != "2026-01-02T03:04:05.006Z" || e.Time != 18 {
		t.Fatalf("time fields: %s %v", e.StartedDateTime, e.Time)
	}
	if e.Response.Content.Text != `{"ok":true}` {
		t.Fatalf("response content should be decoded, got %q", e.Response.Content.Text)
	}
	if e.Request.PostData == nil || e.Request.PostData.Text != `{"name":"it's"}` {
		t.Fatalf("postData: %+v", e.Request.PostData)
	}
	if len(e.Request.QueryString) != 2 || e.Request.QueryString[0].Value != "a b" {
		t.Fatalf("query: %+v", e.Request.QueryString)
	}
	if len(e.Request.Cookies) != 2 || e.Response.Cookies[0].Name != "sid" || !e.Response.Cookies[0].HTTPOnly {
		t.Fatalf("cookies: %+v %+v", e.Request.Cookies, e.Response.Cookies)
	}
	if e.Timings.Connect != 5 || e.Timings.SSL != 3 || e.ServerIPAddress != "93.184.216.34" {
		t.Fatalf("timings/ip: %+v %s", e.Timings, e.ServerIPAddress)
	}
}

func TestCurlRoundTrip(t *testing.T) {
	bash, err1 := exec.LookPath("bash")
	_, err2 := exec.LookPath("curl")
	if err1 != nil || err2 != nil {
		t.Skip("bash/curl not available")
	}
	type got struct {
		method, ct, cookie, path string
		body                     []byte
	}
	ch := make(chan got, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		ch <- got{r.Method, r.Header.Get("Content-Type"), r.Header.Get("Cookie"), r.URL.RequestURI(), b}
	}))
	defer srv.Close()

	bin := []byte{0, 1, 2, '\'', '%', '\\', 0xff, 'z'}
	for _, tc := range []struct {
		name   string
		method string
		body   []byte
	}{{"json", "POST", []byte(`{"name":"it's \"quoted\""}`)}, {"binary", "PUT", bin}, {"get", "GET", nil}, {"dashes", "POST", []byte("--boundary\r\n\x00x")}} {
		t.Run(tc.name, func(t *testing.T) {
			e := sampleEntry()
			e.Method = tc.method
			e.URL = srv.URL + "/v1/items?q=a%20b"
			e.ReqBody = capture.Body{Data: tc.body, Size: int64(len(tc.body))}
			cmd := Curl(e)
			out, err := exec.Command(bash, "-c", cmd+" -s -o /dev/null").CombinedOutput()
			if err != nil {
				t.Fatalf("curl failed: %v\n%s\n%s", err, out, cmd)
			}
			g := <-ch
			if g.method != tc.method || g.path != "/v1/items?q=a%20b" || g.cookie != "sid=abc; theme=dark" {
				t.Fatalf("mismatch: %+v\n%s", g, cmd)
			}
			if !bytes.Equal(g.body, tc.body) && !(len(tc.body) == 0 && len(g.body) == 0) {
				t.Fatalf("body mismatch: %q vs %q\n%s", g.body, tc.body, cmd)
			}
		})
	}
}

func TestCurlFormat(t *testing.T) {
	c := Curl(sampleEntry())
	for _, want := range []string{"curl 'https://api.example.com/v1/items?q=a%20b&x=1'", `--data-raw '{"name":"it'\''s"}'`, "--compressed"} {
		if !strings.Contains(c, want) {
			t.Errorf("missing %q in:\n%s", want, c)
		}
	}
	if strings.Contains(c, "-X 'POST'") || strings.Contains(c, "Host:") {
		t.Errorf("unnecessary -X or Host header:\n%s", c)
	}
}
