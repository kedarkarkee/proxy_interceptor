package api

import (
	"html/template"
	"net/http"

	"github.com/kedarkarkee/proxy_interceptor/internal/ca"
)

var localPage = template.Must(template.New("local").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Proxy Interceptor</title>
<style>
body{font:16px/1.5 -apple-system,Segoe UI,Roboto,sans-serif;max-width:560px;margin:2rem auto;padding:0 1rem;color:#222}
h1{font-size:1.4rem} .ok{color:#188038} a.btn{display:inline-block;margin:.3rem 0;padding:.6rem 1rem;background:#1a73e8;color:#fff;border-radius:6px;text-decoration:none}
code{background:#f1f3f4;padding:.1rem .3rem;border-radius:4px;word-break:break-all} small{color:#666}
</style></head><body>
<h1>Proxy Interceptor</h1>
<p class="ok">&#10003; This device can reach the proxy.</p>
<p>Apps that accept any certificate (like the dev build of the Flutter app) need nothing else.</p>
<h2>Optional: trust the CA certificate</h2>
<p>Only needed for browsers or apps that validate certificates.</p>
<p><a class="btn" href="/cert.crt">Download certificate (.crt)</a><br>
<a class="btn" href="/cert.pem">Download certificate (.pem)</a></p>
<p><small>{{.Subject}}<br>SHA-256: <code>{{.Fingerprint}}</code></small></p>
</body></html>`))

// LocalHandler serves the page shown when a device browses to the proxy
// address directly, including CA certificate downloads.
func LocalHandler(authority *ca.CA) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /cert.pem", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-pem-file")
		w.Header().Set("Content-Disposition", `attachment; filename="proxy-interceptor-ca.pem"`)
		_, _ = w.Write(authority.CertPEM())
	})
	mux.HandleFunc("GET /cert.crt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-x509-ca-cert")
		w.Header().Set("Content-Disposition", `attachment; filename="proxy-interceptor-ca.crt"`)
		_, _ = w.Write(authority.CertDER())
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = localPage.Execute(w, map[string]string{
			"Subject":     authority.Certificate().Subject.CommonName,
			"Fingerprint": authority.Fingerprint(),
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "Proxy Interceptor: not found. Configure this address as an HTTP proxy, don't browse to it.", http.StatusNotFound)
	})
	return mux
}
