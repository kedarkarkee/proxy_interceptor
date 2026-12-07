package decode

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

var payload = []byte(strings.Repeat("hello proxy interceptor ", 100))

func compress(t *testing.T, coding string, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	switch coding {
	case "gzip":
		w := gzip.NewWriter(&buf)
		w.Write(data)
		w.Close()
	case "deflate":
		w := zlib.NewWriter(&buf)
		w.Write(data)
		w.Close()
	case "raw-deflate":
		w, _ := flate.NewWriter(&buf, flate.DefaultCompression)
		w.Write(data)
		w.Close()
	case "br":
		w := brotli.NewWriter(&buf)
		w.Write(data)
		w.Close()
	case "zstd":
		w, _ := zstd.NewWriter(&buf)
		w.Write(data)
		w.Close()
	}
	return buf.Bytes()
}

func TestDecodeAll(t *testing.T) {
	for _, c := range []struct{ header, coding string }{
		{"gzip", "gzip"}, {"x-gzip", "gzip"}, {"deflate", "deflate"},
		{"deflate", "raw-deflate"}, {"br", "br"}, {"zstd", "zstd"}, {"", ""}, {"identity", ""},
	} {
		in := payload
		if c.coding != "" {
			in = compress(t, c.coding, payload)
		}
		out, err := Body(c.header, in)
		if err != nil || !bytes.Equal(out, payload) {
			t.Errorf("%s/%s: err=%v equal=%v", c.header, c.coding, err, bytes.Equal(out, payload))
		}
	}
}

func TestDecodeChained(t *testing.T) {
	in := compress(t, "br", compress(t, "gzip", payload)) // gzip applied first, then br
	out, err := Body("gzip, br", in)
	if err != nil || !bytes.Equal(out, payload) {
		t.Fatalf("chained decode failed: %v", err)
	}
}

func TestDecodeTruncatedReturnsPartial(t *testing.T) {
	big := bytes.Repeat([]byte("abcdefghij"), 100000)
	z := compress(t, "gzip", big)
	out, err := Body("gzip", z[:len(z)/2])
	if err == nil {
		t.Fatal("expected error for truncated gzip")
	}
	if len(out) == 0 || !bytes.HasPrefix(big, out) {
		t.Fatalf("expected partial prefix, got %d bytes", len(out))
	}
}

func TestDecodeUnknown(t *testing.T) {
	out, err := Body("compress", []byte("x"))
	if err == nil || string(out) != "x" {
		t.Fatalf("unknown coding: %v %q", err, out)
	}
}
