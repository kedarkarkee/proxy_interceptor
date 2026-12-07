# internal/config

**Purpose:** remember user choices between launches: the proxy port, proxy settings, and the names QA give
their devices.

**Used by:** `app.go` (load at start-up), `api` (save after changes). **Uses:** `proxy` (for `proxy.Settings`).

## Files

| File | What it does |
|---|---|
| `config.go` | `Config` holds `Port`, `Proxy` (a `proxy.Settings`) and `DeviceLabels` (device ID → friendly name). `Dir()` returns the data directory: `~/Library/Application Support/ProxyInterceptor` on macOS, `%AppData%\ProxyInterceptor` on Windows, or `$PROXY_INTERCEPTOR_HOME` if set. The CA files live there too. `Load(dir)` returns defaults when there's no file, and repairs invalid values (bad port, bad IP filters). `Save(dir, cfg)` writes `config.json` atomically (temp file + rename) with mode 0600. `Default()` gives port 8888 and default proxy settings. |

## Example `config.json`
```json
{
  "port": 8888,
  "proxy": {
    "maxBodyBytes": 10485760,
    "interceptTLS": true,
    "upstreamInsecure": false,
    "passthroughHosts": ["*.apple.com"],
    "allowedClients": [],
    "autoPassthrough": true,
    "deviceHeader": "X-QA-Device"
  },
  "deviceLabels": { "Pixel 7 | Android 15 | v2.3.1 (412)": "Ram's Pixel" }
}
```
Covered indirectly by `internal/api` tests (port, settings and label persistence).
