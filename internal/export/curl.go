package export

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/kedarkarkee/proxy_interceptor/internal/capture"
)

// curlSkip are headers curl computes itself or that only make sense hop-by-hop.
var curlSkip = map[string]bool{
	"Host": true, "Content-Length": true, "Connection": true, "Proxy-Connection": true,
	"Proxy-Authorization": true, "Transfer-Encoding": true, "Keep-Alive": true,
	"Accept-Encoding": true, "Upgrade": true, "Te": true,
}

// Curl renders the request of e as a POSIX shell curl command.
func Curl(e *capture.Entry) string {
	var b strings.Builder
	body := e.ReqBody.Data
	hasBody := len(body) > 0
	binary := hasBody && (!utf8.Valid(body) || strings.ContainsRune(string(body), 0))
	if binary {
		// Shell arguments cannot carry NUL bytes, so pipe the body in.
		b.WriteString("printf -- " + printfQuote(body) + " | \\\n")
	}
	b.WriteString("curl " + shellQuote(e.URL))
	switch {
	case e.Method == http.MethodGet && !hasBody:
	case e.Method == http.MethodPost && hasBody:
	case e.Method == http.MethodHead:
		b.WriteString(" \\\n  --head")
	default:
		b.WriteString(" \\\n  -X " + shellQuote(e.Method))
	}
	keys := make([]string, 0, len(e.ReqHeaders))
	for k := range e.ReqHeaders {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if curlSkip[http.CanonicalHeaderKey(k)] {
			continue
		}
		for _, v := range e.ReqHeaders[k] {
			b.WriteString(" \\\n  -H " + shellQuote(k+": "+v))
		}
	}
	if hasBody {
		if binary {
			b.WriteString(" \\\n  --data-binary @-")
		} else {
			b.WriteString(" \\\n  --data-raw " + shellQuote(string(body)))
		}
	}
	if e.ReqHeaders.Get("Accept-Encoding") != "" {
		b.WriteString(" \\\n  --compressed")
	}
	if e.ReqBody.Truncated {
		fmt.Fprintf(&b, "\n# WARNING: request body was truncated (captured %d of %d bytes)", len(body), e.ReqBody.Size)
	}
	return b.String()
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// printfQuote renders arbitrary bytes as a single-quoted printf format string.
func printfQuote(data []byte) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, c := range data {
		switch {
		case c == '%':
			b.WriteString("%%")
		case c == '\\':
			b.WriteString(`\\`)
		case c == '\'':
			b.WriteString(`\x27`)
		case c >= 0x20 && c < 0x7f:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, `\x%02x`, c)
		}
	}
	b.WriteByte('\'')
	return b.String()
}
