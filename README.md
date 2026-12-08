# Proxy Interceptor

A desktop HTTP(S) debugging proxy for QA. Point a test device (e.g. the
Flutter app's dev build) at the address shown on the first screen, and every
request appears live in a Chrome-DevTools-style Network view — headers,
payloads, JSON previews, responses, cookies, timings and WebSocket messages.

- **macOS** (13+, Apple Silicon and Intel) and **Windows** (10/11, x64 and ARM64), both built from a Mac.
- **HTTPS is decrypted** on the fly. Apps that accept any certificate (the Flutter dev build) need no setup; others can install the local CA.
- **Multiple devices** at once, identified by the `X-QA-Device` header the app sends, with per-device colours, filters and names.
- **Export** to HAR (opens in Chrome DevTools, Charles, Proxyman) or copy as cURL.
- Single binary, no runtime dependencies. Captures stay in memory unless exported.

![Network view](docs/images/network.png)

## Quick start (QA)

1. Install: open the `.dmg` (macOS) or unzip and run `ProxyInterceptor.exe` (Windows).
   First launch on an unsigned build: see [docs/QA_GUIDE.md](docs/QA_GUIDE.md#install).
   **Have Go 1.27+?** `go install github.com/kedarkarkee/proxy_interceptor@latest`, then run
   `proxy_interceptor --headless` (UI in the browser, no security prompts; see [QA guide](docs/QA_GUIDE.md#with-go-any-os)).
2. Allow incoming connections when the OS firewall asks.
3. The **Setup** screen shows the address, e.g. `192.168.1.9 : 8888`. Enter it in the app's dev settings (or scan the QR code).
4. Use the app; open the **Network** tab.

Full guide: [docs/QA_GUIDE.md](docs/QA_GUIDE.md) · Flutter integration: [docs/FLUTTER_CLIENT.md](docs/FLUTTER_CLIENT.md)

## Quick start (developers)

```sh
go run . --headless          # UI opens in your browser, proxy on :8888
make test                    # unit + integration tests (race detector)
make e2e                     # real Dart/Dio client through the proxy
make dist                    # .app/.dmg, Windows zips, CLI binaries -> dist/
```

Requirements: Go 1.27+, [Wails v2](https://wails.io) CLI for desktop builds
(`go install github.com/wailsapp/wails/v2/cmd/wails@latest`), Xcode command-line tools.
Optional: Dart (e2e), Node + a Chromium browser (UI smoke test).

See [docs/BUILDING.md](docs/BUILDING.md) and [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## Command-line flags

| Flag | Default | Meaning |
|---|---|---|
| `--headless` | off | Serve the UI in the browser instead of a native window |
| `--port N` | last used, 8888 | Proxy port |
| `--ui-addr` | `127.0.0.1:8899` | Local UI/API address (loopback only; falls back to a random port if busy) |
| `--no-browser` | off | Headless: don't open the browser |
| `--no-autostart` | off | Don't start the proxy at launch |
| `--config-dir` | OS config dir | Where the CA and settings live |
| `-v` | off | Debug logging to stderr |
| `--after-update` | | Internal: added by the self-updater when it relaunches the app (retries busy ports, shows "Updated to …") |
| `--version` | | Print version |

Data directory: `~/Library/Application Support/ProxyInterceptor` (macOS),
`%AppData%\ProxyInterceptor` (Windows). Override with `PROXY_INTERCEPTOR_HOME`.
