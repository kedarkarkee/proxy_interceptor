---
name: debug-capture
description: Diagnose why traffic is missing, failing, undecrypted, unattributed or wrongly displayed in Proxy Interceptor (connectivity, TLS/pinning, 502s, devices, truncation, decoding). Use when a user reports "I don't see requests", "502", "tunnel", "no device name" or similar.
---

# Debug a capture problem

Work from the symptom, and confirm each hypothesis with a command before changing code.

## No requests at all
1. Is the proxy running? `curl -s :8899/api/status` → `running`, `port`, `error` (e.g. port in use).
2. Can the device reach it? Ask QA to open `http://<laptop-ip>:<port>/` in the phone's browser. They should see
   "This device can reach the proxy". If not: different Wi-Fi or client isolation, OS firewall (macOS:
   Settings → Network → Firewall; Windows: Defender prompt, Private networks), or a VPN/virtual address
   picked (see `addresses[].virtual`).
3. Does it reach it but nothing is recorded? Check `paused` in status (recording paused), then
   `settings.allowedClients` (a 403 for unlisted IPs). For Flutter: the app must set `findProxy`, because Dart
   ignores the Wi-Fi proxy (see docs/FLUTTER_CLIENT.md).

## Entries are `tunnel` with "TLS handshake with client failed"
The client rejected the proxy certificate: pinning, CA not installed, or a strict `badCertificateCallback`.
The host is then auto-passthrough (`status.autoPassthrough`). Reset with `POST /api/auto-passthrough/reset`
after fixing the client. Reproduce with a strict Go client (see `TestPinnedClientAutoPassthrough`).

## 502 "could not reach the server"
Check the entry's `error` (`/api/entries/{id}`):
- `x509:` / `certificate` → the upstream uses a self-signed or private-CA certificate. Set
  `upstreamInsecure: true` (Settings → untick *Verify server certificates*).
- `dial tcp` / `no such host` → the laptop can't reach the server (VPN, DNS). Test with
  `curl -v https://host` from the laptop without the proxy.
- `canceled by client` → the app gave up; it's not a proxy bug.

## Wrong or missing device name
- `device` empty and no `deviceInferred` → that IP never sent `X-QA-Device` (the header name is in
  `settings.deviceHeader`).
- Two phones merged → identical header values; the app must make the value unique.
- Dart `FormatException: Invalid HTTP header field value` → non-ASCII in the header value.
- Logic lives in `internal/proxy/devices.go`; unit test `TestDeviceTrackerIdentity`.

## Body problems
- "truncated" → `maxBodyBytes` (Settings; default 10 MB). Clients still receive everything.
- "Could not fully decode" → truncated compressed body, or an unknown Content-Encoding. Compare
  `/body/res?raw=1` with the decoded version. Decoders are in `internal/decode`.
- Wrong Preview/Response type → `isTextual` in `internal/api/api.go` and `ResourceType` in `internal/capture`.

## Deeper inspection
- Run with `-v` for debug logs (UI requests, proxy server errors).
- Write a failing test in `internal/proxy/proxy_test.go` using the `newHarness` helper with an
  `httptest` upstream before fixing anything.
