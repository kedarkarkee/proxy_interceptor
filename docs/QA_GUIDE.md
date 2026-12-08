# QA Guide

## Install

### macOS
1. Open `ProxyInterceptor-<version>-macos.dmg` and drag **Proxy Interceptor** to Applications.
2. The build is not notarized, so the first launch is blocked. **Right-click the app → Open → Open.**
   (Or System Settings → Privacy & Security → "Open Anyway".)
3. When macOS asks *"Do you want the application to accept incoming network connections?"* click **Allow**.
   If you clicked Deny: System Settings → Network → Firewall → Options → set Proxy Interceptor to *Allow*.

### Windows
1. Unzip `ProxyInterceptor-<version>-windows-amd64.zip` (use `arm64` on ARM laptops) and run `ProxyInterceptor.exe`.
2. SmartScreen may say *"Windows protected your PC"* → **More info → Run anyway**.
3. In the Windows Defender Firewall prompt, tick **Private networks** and click **Allow access**.
4. The window needs Microsoft Edge WebView2, which is preinstalled on Windows 10/11. If the window is blank,
   install the "Evergreen" WebView2 runtime from Microsoft.

### With Go (any OS)
If you have Go 1.27 or newer (an older Go downloads the right version by itself), you don't need the
dmg/zip and get no security prompts, because you build it on your own machine:
```sh
go install github.com/kedarkarkee/proxy_interceptor@latest
proxy_interceptor --headless
```
The binary goes to `~/go/bin` (Windows: `%USERPROFILE%\go\bin`). Add that folder to your `PATH`, or run it by
its full path. `--headless` opens the UI in your browser (at `http://127.0.0.1:8899`) instead of a window;
everything else is the same. Allow incoming connections when the firewall asks. Stop it with Ctrl+C.
- **Update:** run the same `go install …@latest` again. The in-app updater is off for this install.
  If a release published minutes ago isn't picked up yet, use the exact version, e.g. `…@v1.0.2`.
- Settings and the CA certificate are shared with the desktop app, so you can switch between them.
- Linux works too.

### Keep it where it can update itself
The app updates itself (see [Updates](#updates)). For that it must be able to replace its own files:
- **macOS:** run it from **Applications** (or any folder in your home), not straight from the dmg or from Downloads.
- **Windows:** keep the unzipped folder somewhere you own, e.g. `Documents\ProxyInterceptor` or your desktop,
  not `Program Files`.

## Updates
The app checks GitHub for a new version shortly after it starts and then every 6 hours. When one exists,
a blue bar appears under the top bar:
- **Update & restart** downloads the new version, checks its signature, replaces the app and reopens it.
  This takes a few seconds. Captured requests are lost (they are only kept in memory), so export a HAR first
  if you need them. No Gatekeeper or SmartScreen warning appears again.
- **What's new** shows the release notes. **Later** hides the bar until the next version.
- If the bar says the app can't update itself (wrong folder, see above), click **Download** and install the
  new version by hand.

**Settings → Check for updates** checks immediately.

## Connect a device

The **Setup** screen shows the proxy address in large text, e.g. `192.168.1.9 : 8888`.

- The laptop and the device must be on the **same Wi-Fi/LAN**. Guest or "client isolation" networks block this.
- If the laptop has several addresses (VPN, Docker…), pick the Wi-Fi/Ethernet one in **Network address**.
  The proxy listens on all of them; the dropdown only changes what is displayed.
- **Port**: change it and click *Restart on port* if 8888 is taken. The port is remembered.

### Flutter app (dev build)
Dart ignores the phone's Wi-Fi proxy setting — the app itself must be told the address.
Enter `192.168.1.9:8888` (your address) in the app's QA/dev settings, or scan the QR code.
No certificate install is needed: the dev build accepts the proxy's certificate.

### Browsers / other apps (optional)
Set the device's Wi-Fi proxy to *Manual* with the same host and port. To decrypt HTTPS for apps that check
certificates, open `http://<address>:<port>/` on the device and install the CA certificate
(iOS: also enable it under Settings → General → About → Certificate Trust Settings).

## Several devices

Point all your devices at the same laptop. The app sends an `X-QA-Device` header, so each phone shows up by name:

- **Setup → Connected devices** lists every device with request count and last activity.
  Click a name to rename it (e.g. *Ram's Pixel*). Names are saved on this laptop.
- The **Device** column and a coloured stripe on each row show which device made the request.
- **Device chips** (right side of the type bar) filter to one or several devices. *All* resets.
- Requests that don't carry the header (image downloads, WebSockets) are attributed to the last device seen
  from the same IP; the detail pane says "inferred from IP".

Two QA on the same network should each run their own copy and use their own laptop's address. To make sure
nobody else's device ends up in your capture, list your devices' IPs in **Settings → Only allow these client IPs**.

## The Network view

| Action | How |
|---|---|
| Inspect a request | Click a row (↑/↓ to move, Esc to close) |
| Filter | Type in the filter box (syntax below), type chips (Fetch/XHR, Img…), *Errors* checkbox, device chips |
| Pause recording | Red dot button (traffic keeps flowing, just isn't recorded) |
| Clear | ⊘ button or ⌘/Ctrl+K |
| Copy as cURL / URL / body | Right-click a row, or links in the Headers tab |
| Export HAR | *Export HAR* button (exports what the filter shows) or right-click → this request |

Detail tabs: **Headers** (general info, response and request headers, raw view), **Payload** (query string,
JSON/form/multipart body), **Preview** (JSON tree, images, sandboxed HTML), **Response** (raw text, pretty print,
save), **Messages** (WebSocket frames), **Cookies**, **Timing** (DNS, connect, TLS, waiting/TTFB, download).

### Filter syntax
Space-separated terms must all match. Prefix with `-` to exclude.

| Term | Matches |
|---|---|
| `login` | URL contains "login" |
| `method:POST` | HTTP method |
| `status:404` `status:4xx` `status:>=500` `status:failed` | status code |
| `domain:api.example.com` `domain:*.example.com` | host |
| `device:pixel` | device name or `X-QA-Device` value |
| `client:192.168.1.40` | device IP |
| `is:error` `is:pending` `is:ws` `is:decrypted` `is:tunnel` | state / kind |
| `larger-than:100k` | response size |
| `/regex/` | URL regular expression |
| `-domain:analytics.example.com` | exclude |

## Settings (gear icon)

- **Decrypt HTTPS** — off means everything is tunnelled (you only see host names).
- **Verify server certificates** — turn off for dev servers with self-signed certificates (otherwise those requests fail with 502).
- **Stop decrypting hosts whose client rejects the proxy certificate** — keeps pinned apps working; affected hosts are listed with a reset link.
- **Max captured body size** — larger bodies are still forwarded in full but only the first N MB are shown.
- **Never decrypt these hosts** — e.g. `*.apple.com`.
- **Only allow these client IPs** — IPs or CIDRs, one per line.
- **Check for updates** — at the bottom, next to the version.

## Troubleshooting

| Symptom | Fix |
|---|---|
| Device can't connect / requests time out | Same Wi-Fi? Firewall allowed? Correct address (not a VPN address)? Try opening `http://<address>:<port>/` in the phone's browser — you should see "This device can reach the proxy". |
| No requests appear but the app works | The app isn't using the proxy: check the address in the app's dev settings. Flutter ignores the Wi-Fi proxy. |
| Requests show **502** with "could not reach the server" | The laptop can't reach the server (VPN needed?), or the server's certificate is self-signed → untick *Verify server certificates*. |
| Rows say **tunnel** with "TLS handshake failed" | That client doesn't trust the proxy certificate (certificate pinning or CA not installed). Future connections to that host are tunnelled so the app keeps working. |
| "Port 8888 is already in use" | Another program (or a second copy) uses it. Choose another port. |
| Body says "truncated" | Raise *Max captured body size* in Settings. |
| "Can't update itself here" in the update bar | Move the app to Applications (macOS) or a folder in your user folder (Windows), reopen it, and click Update again. Or use **Download**. |
| Update failed | Click **Update & restart** again. It retries the whole download, and your current version keeps working. |
| Some requests have no device name | They came from an IP that has never sent the `X-QA-Device` header (e.g. a browser). |
