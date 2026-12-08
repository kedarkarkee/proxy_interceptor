# internal/api

**Purpose:** the backend for the user interface. The desktop window (Wails) and the browser (headless mode)
both load the UI and call `/api/...` on this `http.Handler`. It also provides the small web page devices
see when they open the proxy address directly.

**Used by:** `app.go` (serves it on `127.0.0.1:8899` and inside the Wails window).
**Uses:** `proxy`, `capture`, `ca`, `config`, `export`, `decode`, `netinfo`, `update` (status type), and `skip2/go-qrcode`.

## Files

| File | What it does |
|---|---|
| `api.go` | `Server`, created with `New(s, cfg)`, and its routes (`routes()` lists every endpoint). **Security:** `ServeHTTP` accepts only loopback or Wails hosts, which blocks DNS rebinding, and rejects state-changing requests from other origins. **Proxy control:** `StartProxy` (remembers the port; friendly "port in use" message), stop, settings. **Status:** `handleStatus` returns running state, addresses, devices with display names (`clientViews` applies labels from config), settings and CA info. **Devices:** `handleLabel` renames a device. **Entries:** `handleEntries` (polling), `handleEntry` (detail with header lists, query params, cookies, body info, multipart parts via `parseMultipart`), `handleBody` (decoded or raw bytes with a sandbox CSP, so captured HTML/JS can't run in the UI), `handleCurl`. **Export:** HAR download, or save via a native dialog in desktop mode. **Misc:** CA download, clipboard and open-URL (desktop only, through the `Desktop` interface), and `handleQR` (PNG QR code). `isTextual` decides whether a body is shown as text or as a hex dump. |
| `local.go` | `LocalHandler(ca)` serves the page at `http://<proxy-ip>:<port>/`, which confirms "this device can reach the proxy" and offers `/cert.crt` and `/cert.pem` CA downloads. It's mounted on the proxy port, not the UI port. |
| `update.go` | Self-update endpoints over the `Updater` interface (implemented by `internal/update`). `GET /api/update` returns the status. `POST /api/update/check` checks now. `POST /api/update/install` answers 202, then installs in the background, relaunches and calls `Server.Quit`. It returns 409 when installing isn't possible or is already running, and 501 without an updater. The status is also embedded in `/api/status` as `update`, so the UI's regular status poll shows the banner and progress. |
| `update_test.go` | Update endpoints with a fake updater (check, install → relaunch → quit, 409/501 cases). |
| `api_test.go` | Start/stop/status and port persistence, Host/Origin protection, entries polling and detail (query, cookies, decoded gzip, multipart, cURL, HAR), settings validation and persistence, QR and CA, the device page, device labels. |

## The `Desktop` interface
In the native window, browsers' download and clipboard features aren't available. `app.go` passes an
implementation (`desktop_wails.go`) with `SaveFile`, `SetClipboard` and `OpenURL`. In headless mode it is
`nil`: those endpoints return 501, and the UI uses normal browser downloads instead.

## Adding an endpoint
Add it in `routes()`, use `readJSON` / `writeJSON` / `httpError`, and add a test in `api_test.go`. The UI
calls it with the `api()` helper in `web/static/app.js`.
