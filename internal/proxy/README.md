# internal/proxy

**Purpose:** the heart of the app. A forward HTTP proxy that QA devices connect to. It forwards every request
to the real server, decrypts HTTPS (man-in-the-middle with certificates from `internal/ca`), works out which
test device sent it, and records the whole exchange into a `capture.Store`.

**Used by:** `app.go` (creates and starts it), `internal/api` (start/stop, settings, device list).
**Uses:** `capture` (records), `ca` (certificates), the standard library's `net/http` and `httputil.ReverseProxy`.

## Files

| File | What it does |
|---|---|
| `proxy.go` | The `Proxy` type and its lifecycle (`New`, `Start`, `Stop`, `Running`, `Addr`). `Settings` (body limit, HTTPS on/off, upstream verification, passthrough hosts, allowed client IPs, auto-passthrough, device header name) with `Validate`. `serveProxy` is the entry point for every connection on the proxy port: it decides between CONNECT, a normal proxy request, and a request addressed to the proxy itself (`serveLocal` serves the device page and prevents loops via `isSelf`). Also the client IP allow-list (`clientAllowed`) and passthrough-host matching (`isPassthrough`). |
| `forward.go` | Forwarding one HTTP request and recording it. `forward` creates the `capture.Entry`, tees the request body, and hands off to an `httputil.ReverseProxy` (`newReverseProxy`). `tracingTransport` measures DNS/connect/TLS/send/wait timings with `httptrace`. `modifyResponse` records status and headers and wraps the response body in `respRecorder`, which saves the body and finalises the entry when the body is closed. `errorHandler` records failures and returns a 502 to the client. Two `http.Transport`s: one that verifies server certificates and one that doesn't (for self-signed dev servers). |
| `connect.go` | HTTPS. `handleConnect` answers `CONNECT host:443` with 200, then peeks at the first byte. TLS starts a TLS server using a certificate for that host and pushes the decrypted connection into `chanListener`, where a second internal `http.Server` serves it (`serveMITM` → `forward`). Plain HTTP goes the same way without TLS. Anything else becomes a raw `tunnel` with byte counters. `recordHandshakeFailure` logs clients that reject our certificate (pinning) and adds the host to auto-passthrough. |
| `ws.go` | WebSocket capture. `wsRecorder` wraps the upgraded upstream connection. `frameParser` decodes RFC 6455 frames incrementally in each direction (masking, 16/64-bit lengths, fragmented messages, control frames) and appends `capture.WSMessage`s. Limits: 5,000 messages per connection, 1 MB per message. |
| `devices.go` | Device identification. Each request is matched to a device by the `X-QA-Device` header (`DefaultDeviceHeader`). Requests without it are attributed to the last device seen from the same IP and marked inferred. `ClientInfo` describes one device; `Clients()` lists them and `ClearClients()` resets. |
| `proxy_test.go` | Integration tests using real local servers (`httptest`) and the `newHarness` helper: plain HTTP, HTTPS POST, keep-alive, upstream certificate errors, gzip, truncation, streaming, upstream down, passthrough, pinned clients and auto-passthrough, self-requests, allow-list, WebSocket through MITM. |
| `devices_test.go` | Device tracker unit test (IP changes, inference, merging), header capture through a real proxy, tunnel attribution. |

## Life of a request

```
device ──▶ serveProxy ─┬─ CONNECT ─▶ handleConnect ─┬─ TLS ─▶ tls.Server ─▶ chanListener ─▶ mitmSrv ─▶ serveMITM ─┐
                       │                            ├─ HTTP ───────────────▶ chanListener ───────────────────────┤
                       │                            └─ other/passthrough ─▶ tunnel (bytes only)                   │
                       ├─ absolute URL ──────────────────────────────────────────────────────────────────────────▶ forward ─▶ ReverseProxy ─▶ server
                       └─ addressed to proxy ─▶ serveLocal (not recorded)
```

## Things to know
- **Transparency:** requests are forwarded unchanged. The only deliberate change is removing
  `Sec-WebSocket-Extensions`, so frames arrive uncompressed and readable. Your `X-QA-Device` header reaches
  the server as sent.
- The upstream transport never uses the system proxy (`Proxy: nil`), because that could be this proxy and
  cause a loop.
- `DisableCompression: true`: bodies pass through compressed. Decoding happens only for display
  (`internal/decode`).
- Toward the device, only HTTP/1.1 is offered (ALPN). Toward servers, HTTP/2 is used when available.
- `Stop()` closes the listeners, every hijacked connection and every tunnel. `Start()` can be called again,
  e.g. to change the port.
