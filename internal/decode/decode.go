// Package decode undoes HTTP Content-Encoding for display purposes.
package decode

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"fmt"
	"io"
	"strings"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

// MaxDecoded caps the decoded output to protect against decompression bombs.
const MaxDecoded = 64 << 20

// Body decodes data according to a Content-Encoding header value, which may
// list several codings ("gzip, br"), applied in order. Unknown codings return
// an error and the input unchanged. On a partial failure (e.g. a truncated
// capture) the bytes decoded so far are returned together with the error.
func Body(contentEncoding string, data []byte) ([]byte, error) {
	codings := strings.Split(contentEncoding, ",")
	out := data
	// Codings are listed in the order they were applied; undo in reverse.
	for i := len(codings) - 1; i >= 0; i-- {
		c := strings.ToLower(strings.TrimSpace(codings[i]))
		if c == "" || c == "identity" {
			continue
		}
		dec, err := one(c, out)
		if err != nil {
			if len(dec) > 0 {
				return dec, err
			}
			return data, err
		}
		out = dec
	}
	return out, nil
}

func one(coding string, data []byte) ([]byte, error) {
	var r io.Reader
	switch coding {
	case "gzip", "x-gzip":
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("gzip: %w", err)
		}
		defer zr.Close()
		r = zr
	case "deflate":
		// "deflate" is supposed to be zlib-wrapped, but many servers send raw deflate.
		if zr, err := zlib.NewReader(bytes.NewReader(data)); err == nil {
			defer zr.Close()
			r = zr
		} else {
			fr := flate.NewReader(bytes.NewReader(data))
			defer fr.Close()
			r = fr
		}
	case "br":
		r = brotli.NewReader(bytes.NewReader(data))
	case "zstd":
		zr, err := zstd.NewReader(bytes.NewReader(data), zstd.WithDecoderMaxMemory(MaxDecoded))
		if err != nil {
			return nil, fmt.Errorf("zstd: %w", err)
		}
		defer zr.Close()
		r = zr
	default:
		return nil, fmt.Errorf("unsupported content-encoding %q", coding)
	}
	out, err := io.ReadAll(io.LimitReader(r, MaxDecoded))
	if err != nil {
		return out, fmt.Errorf("%s: %w", coding, err)
	}
	return out, nil
}
