# Architecture

```
 test device ──HTTP proxy──▶ :8888  internal/proxy ──▶ real servers
                                      │ records
                                      ▼
                              internal/capture.Store (in memory)
                                      ▲ reads
 Wails window / browser ──▶ internal/api (http.Handler) ◀── web/static (embedded UI)
```

## Packages

| Path | Responsibility |
|---|---|
| `main.go`, `app.go` | Flags, wiring, headless mode (UI server on loopback + browser) |
| `desktop_wails.go` (`//go:build desktop`) / `desktop_stub.go` | Native window via Wails; plain `go build` has no CGO/webview and always runs headless |
| `internal/proxy` | The proxy: forwarding, CONNECT/MITM, tunnels, WebSocket frame capture, device tracking |
| `internal/capture` | `Entry` model, bounded `Store`, `LimitBuffer`, resource-type classification |
| `internal/ca` | Root CA (persisted) and per-host leaf certificates (cached, one shared ECDSA key) |
| `internal/api` | REST API for the UI, device-facing page on the proxy port (`LocalHandler`) |
| `internal/export` | HAR 1.2, cURL, header/cookie/query helpers |
| `internal/decode` | Content-Encoding decoding for display (gzip, deflate, br, zstd; partial on truncation) |
| `internal/netinfo` | LAN address detection, picks the "recommended" Wi-Fi/Ethernet IP |
| `internal/config` | `config.json` (port, proxy settings, device labels) |
| `internal/update` | Self-update from GitHub Releases (ed25519-signed `latest.json`, download, swap, relaunch) |
| `scripts/release`, `scripts/release.sh` | Signing key generation, manifest signing, publishing with `gh` |
| `web/static` | `index.html`, `style.css`, `app.js` — plain JS, no build step, embedded with `go:embed` |
| `internal/e2e` (`//go:build e2e`) | Drives the Dart/Dio client in `test/dart_client` |
| `test/ui` | puppeteer-core browser smoke test |

## Request flow

**Plain HTTP.** The client sends `GET http://host/path`. `serveProxy` sees an absolute URL and calls
`forward`, which creates an `Entry`, tees the request body into a `LimitBuffer`, and hands the request to an
`httputil.ReverseProxy`. `ReverseProxy` handles hop-by-hop headers, streaming/flush and `101 Switching
Protocols`. A custom `RoundTripper` attaches an `httptrace.ClientTrace` for DNS/connect/TLS/TTFB timings.
`ModifyResponse` records status/headers and wraps the body in `respRecorder`, which finalises the entry
when the body is closed (complete, interrupted, or aborted by the client).

**HTTPS.** The client sends `CONNECT host:443`. `handleConnect` hijacks the connection, replies `200`, and
peeks at the first byte:
- `0x16` (TLS ClientHello) → `tls.Server` with a leaf for the SNI name (fallback: CONNECT host), ALPN
  `http/1.1` only. The decrypted connection is pushed into `chanListener`, served by a second
  `http.Server` (`mitmSrv`) whose `ConnContext` carries the CONNECT target. Its handler calls the same
  `forward`, with scheme `https`.
- An uppercase letter → plain HTTP inside the tunnel (e.g. `ws://` via CONNECT), same path, scheme `http`.
- Anything else, or nothing within 10 s (server-speaks-first) → raw `tunnel` with byte counters.

A failed client handshake (pinning, untrusted CA) is recorded as an error tunnel entry. With
`AutoPassthrough` the host is added to an in-memory set, so later connections are tunnelled undecrypted.

**WebSockets.** The `Sec-WebSocket-Extensions` header is stripped upstream so frames are uncompressed. On
`101`, the upstream `ReadWriteCloser` is wrapped by `wsRecorder`: reads are server→client, writes are
client→server. Each direction has an incremental RFC 6455 `frameParser` (masking, 16/64-bit lengths,
fragmentation, interleaved control frames).

**Requests to the proxy itself.** These are relative URLs, or absolute URLs pointing at a local IP and the
proxy port. They go to `LocalHandler` (a "this device can reach the proxy" page plus CA download) and are
not recorded. This also prevents proxy loops.

## Devices

`deviceTracker` (`internal/proxy/devices.go`) keys clients by the `X-QA-Device` value (setting
`DeviceHeader`), else `ip:<addr>`. It remembers the last device per IP so requests without the header are
attributed (`Entry.DeviceInferred`). The first header from an IP folds any earlier IP-only record into the
device. CONNECT itself isn't counted; the requests inside it are. Labels live in `config.DeviceLabels` and
are applied in `api.clientViews` (`Name` = label, else header, else IP).

## Store and live updates

`capture.Store` keeps entries in ID order and evicts the oldest beyond 10,000 entries or about 1 GiB of
body data. Every mutation (`Add`, `Update`) bumps a global `seq` and stamps the entry. The UI polls
`GET /api/entries?epoch=E&since=S` every 400 ms and receives summaries of changed entries, plus `minId`
(evictions) and `epoch` (a change means `Clear` happened, so the UI resets). We use polling instead of
WebSocket/SSE because the Wails asset server cannot do WebSocket upgrades; polling works identically in the
window and the browser. `Get`/`Snapshot` return copies, and body byte slices are immutable once committed.

## API (all under the loopback UI server and the Wails asset server)

| Endpoint | Purpose |
|---|---|
| `GET /api/status` | running, port, addresses, devices (with names), settings, CA info, desktop flag |
| `POST /api/proxy/start` `{port}` · `POST /api/proxy/stop` | control (port persisted) |
| `PUT /api/settings` | proxy settings (validated, persisted) |
| `POST /api/auto-passthrough/reset` | forget auto-tunnelled hosts |
| `PUT /api/clients/label` `{id,label}` · `POST /api/clients/clear` | device names / list |
| `GET /api/entries?epoch&since` | changes since seq |
| `GET /api/entries/{id}` | detail: headers list, query, cookies, body info, multipart parts |
| `GET /api/entries/{id}/body/{req\|res}[?raw=1][&download=1]` | body bytes, decoded by default; sandbox CSP |
| `POST /api/entries/{id}/body/{which}/save` | desktop save dialog |
| `GET /api/entries/{id}/curl` | bash cURL (binary bodies piped via `printf --`) |
| `POST /api/clear` · `POST /api/pause` `{paused}` | store control |
| `GET /api/export/har?ids=` · `POST /api/export/har/save` | HAR |
| `GET /api/ca/cert.pem` · `/cert.crt` · `POST /api/ca/save` | CA |
| `POST /api/clipboard` · `POST /api/open` | desktop-only helpers (501 headless) |
| `GET /api/qr?text=&size=` | PNG QR code |
| `GET /api/update` · `POST /api/update/check` · `POST /api/update/install` | self-update status, check now, install + relaunch (202) |

## Security model

- The UI/API has no authentication, so it **binds to loopback only** (`--ui-addr` rejects anything else).
  `ServeHTTP` rejects non-loopback `Host` headers (DNS rebinding) and cross-origin `Origin` headers on
  state-changing requests. The Wails hosts `wails` and `wails.localhost` are allowed.
- Body responses carry `Content-Security-Policy: sandbox` and `nosniff`. The HTML preview uses
  `<iframe sandbox srcdoc>`, so captured scripts never run in the UI origin.
- The proxy port is open to the LAN by design. `AllowedClients` (IPs/CIDRs) restricts it.
- The CA private key is stored with mode 0600 in the config directory. Leaf certificates are valid for 390
  days (under Apple's 398-day limit). The CA is valid for 10 years and is regenerated if it is missing,
  corrupt or about to expire.
- Upstream TLS is verified by default. `UpstreamInsecure` is an explicit opt-in for self-signed dev servers.

## Self-update

`update.Updater` checks `github.com/<Repo>/releases/latest/download/latest.json` (and `.sig`) 5 s after
start, then every 6 h. The manifest must carry a valid ed25519 signature from the key in
`internal/update/pubkey.go`, and the downloaded asset must match its SHA-256 and size. Status is embedded in
`/api/status`, so the UI's existing poll drives the banner. On install, the new version is staged next to
the app, the app is renamed to `.old` (rolled back on failure), and the new one is moved in. The new process
starts with the same flags plus `--after-update` and retries the UI and proxy ports for up to 10 s while the
old process exits. `.old` is deleted at the next start. macOS swaps the whole `.app` and relaunches via
`open -n`. Windows renames the running `.exe` (allowed, unlike overwriting it) and starts the new one. A
signature is never skipped. Dev builds (version not `x.y.z`) and builds without `Repo` don't check at all.

## Desktop specifics

- Wails v2 with `AssetServer.Handler = api.Server` and no `Assets`: every request, static or API, goes to
  Go. The loopback UI server also runs in desktop mode, so scripts and tests can use the API.
- WKWebView/WebView2 have no download support, so in desktop mode the UI calls `*/save` endpoints that open
  native save dialogs. The clipboard also goes through the backend.
- Building for Windows needs no CGO (go-webview2), so `wails build -platform windows/*` works from macOS.
  The macOS build needs CGO and targets macOS 13+, because Go 1.27 requires it.
