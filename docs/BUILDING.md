# Building and testing

## Prerequisites (macOS build machine)

| Tool | Why | Install |
|---|---|---|
| Go 1.27+ | everything | `brew install go` |
| Xcode command-line tools | macOS desktop build (CGO, `hdiutil`, `lipo`) | `xcode-select --install` |
| Wails v2 CLI | desktop packaging (.app, Windows .exe with icon/manifest) | `go install github.com/wailsapp/wails/v2/cmd/wails@latest` |
| Dart SDK (optional) | `make e2e` | via Flutter/FVM |
| Node 18+ and Chrome/Brave/Edge (optional) | `make ui-smoke` | |
| GitHub CLI (releases only) | `make release` | `brew install gh && gh auth login` |

Nothing else is needed: the frontend is plain HTML/CSS/JS embedded with `go:embed` (no npm build).
Wails is configured with empty frontend install/build commands.

## Make targets

```sh
make run            # go run . --headless (UI in browser). Pass flags: make run ARGS="--port 9999"
make run-desktop    # quick arm64 .app build + open
make test           # go test -race ./...
make e2e            # real Dart/Dio client through the proxy (internal/e2e, build tag e2e)
make ui-smoke       # browser smoke test; start the app first (see below)
make dist           # everything below into dist/
make mac            # dist/Proxy Interceptor.app, …-macos.dmg, …-macos.zip (universal arm64+x86_64)
make windows        # dist/…-windows-amd64.zip, …-windows-arm64.zip (cross-compiled, no CGO)
make cli            # dist/cli/proxy-interceptor-<os>-<arch> headless binaries (pure Go, CGO_ENABLED=0)
make release VERSION=1.3.0      # build, sign and publish to GitHub Releases (see below)
make release-dry VERSION=1.3.0  # same, without uploading
make icon           # regenerate build/appicon.png from scripts/genicon
```

`scripts/build.sh` runs `go test ./...` first and aborts on failure. The version comes from `VERSION=…`,
else from `git describe`. The update source comes from `UPDATE_REPO=owner/name`, else from a GitHub `origin`
remote. It is baked in with `-X github.com/kedarkarkee/proxy_interceptor/internal/update.Repo=…`. Builds without a repo, or with a
version that isn't `x.y.z`, have self-update disabled.

## UI smoke test

```sh
go build -o /tmp/pi . && /tmp/pi --headless --no-browser --config-dir "$(mktemp -d)" \
  --port 18888 --ui-addr 127.0.0.1:18899 &
make ui-smoke        # env: UI_URL, PROXY, BROWSER
```

The test starts its own upstream server, sends traffic as two named devices, then drives the UI with
puppeteer-core: setup screen, table, filters, every detail tab, device chips, renaming, context menu,
settings and clear. Screenshots are written to `test/ui/screenshots/`. It fails on any JS error, except the
expected "blocked script" message from the sandboxed HTML preview.

## Releases and self-update (GitHub Releases)

Installed apps update themselves from the **latest release** of a **public** GitHub repo. Assets of a
private repo need authentication. A releases-only public repo, with just a README, is fine if the source
should stay private. Details are in [`internal/update/README.md`](../internal/update/README.md).

### One-time setup
1. **Signing key.** It already exists if `internal/update/pubkey.go` has a key. Otherwise:
   ```sh
   go run ./scripts/release keygen     # writes ~/.proxy-interceptor/release-ed25519.key + pubkey.go
   ```
   **Back up `~/.proxy-interceptor/release-ed25519.key`** (password manager or encrypted drive) and never
   commit it. If it's lost, installed apps reject every future release, and everyone must reinstall by hand
   once you've generated a new key.
2. `brew install gh && gh auth login`
3. Create the public repo and set it as `origin`, or pass `UPDATE_REPO=owner/name` to every build and release.
4. The **first** install is manual (dmg / Windows zip); every later version arrives through the app.

### Each release
1. `make test && make e2e`, then run the UI smoke test. Commit everything (the script refuses a dirty tree)
   and push.
2. Optionally write release notes to a file. By default the notes are the commit subjects since the last tag.
3. ```sh
   VERSION=1.3.0 DRY_RUN=1 scripts/release.sh            # build + sign, show what would be uploaded
   VERSION=1.3.0 NOTES_FILE=notes.md scripts/release.sh  # publish
   ```
   The script:
   - checks the version, a clean tree, `gh` login, and that the signing key matches `pubkey.go`;
   - runs the tests, then `build.sh mac` and `build.sh windows`;
   - writes `dist/release/latest.json` (version, notes, per-platform URL, size and SHA-256) and
     `latest.json.sig`;
   - creates a **draft** release `v1.3.0`, uploads every asset, and only then publishes it as *latest*.

   Uploaded assets: `…-macos.dmg` (first install), `…-macos.zip` (macOS update asset),
   `…-windows-{amd64,arm64}.zip` (first install), `…-windows-{amd64,arm64}.exe` (Windows update assets),
   `latest.json`, `latest.json.sig`.
4. Running apps notice within 6 hours, or immediately via Settings → Check for updates.

Never delete or edit a published release's assets: running apps may be halfway through downloading them.
To withdraw a bad release, publish a newer version. Updates only move forward, never back to an older version.

### `go install` users
Every `vX.Y.Z` tag is also installable with `go install github.com/kedarkarkee/proxy_interceptor@vX.Y.Z`
(`@latest` = highest tag). This needs:
- the module path in `go.mod` to stay `github.com/kedarkarkee/proxy_interceptor` (also `modulePath` in `main.go`);
- no `replace` directives in `go.mod`;
- the repo to stay public.

These builds have no ldflags. `main.resolveVersion` reads the tag from the build info, and the updater shows
"update with go install …" instead of checking (no `Repo`). They are always headless (no `desktop` tag, no
CGO). Tags made before the module path moved (v1.0.0) aren't installable this way. Check a release with
`go install github.com/kedarkarkee/proxy_interceptor@vX.Y.Z && proxy_interceptor --version`. The Go module
proxy can take a few minutes to see a new tag for `@latest`.

### Testing an update locally (no GitHub)
```sh
# build two versions, e.g. 0.9.0 and 0.9.1, with -ldflags "-X main.version=… -X github.com/kedarkarkee/proxy_interceptor/internal/update.Repo=x/y"
go run ./scripts/release manifest -version 0.9.1 -repo x/y -base-url http://127.0.0.1:28777 \
  -out /tmp/srv darwin=/tmp/srv/ProxyInterceptor-0.9.1-macos.zip
(cd /tmp/srv && python3 -m http.server 28777 --bind 127.0.0.1 &)
PROXY_INTERCEPTOR_UPDATE_URL=http://127.0.0.1:28777 "<tmp>/Proxy Interceptor.app/Contents/MacOS/ProxyInterceptor" \
  --headless --no-browser --config-dir "$(mktemp -d)" --port 28888 --ui-addr 127.0.0.1:28899 &
curl -X POST -H 'Content-Type: application/json' 127.0.0.1:28899/api/update/install
curl -s 127.0.0.1:28899/api/update     # a few seconds later: "current":"0.9.1","justUpdated":true
```
The app must be in a writable folder that isn't the dmg or AppTranslocation. The relaunched process doesn't
inherit the env var.

## Signing (not done)

The builds are unsigned. Only the **first** manual install shows a warning: Gatekeeper (right-click → Open)
or SmartScreen (More info → Run anyway). The workarounds are in the QA guide. Updates the app downloads
itself carry no quarantine flag or Mark-of-the-Web, so they launch without prompts. Their integrity comes
from the ed25519 manifest signature instead. To remove the first-install warnings as well:
- **macOS:** a Developer ID Application certificate, then `codesign --deep --options runtime` followed by
  `xcrun notarytool submit … --wait` and `xcrun stapler staple` on the .app/.dmg.
- **Windows:** an Authenticode certificate, then `osslsigncode` (runs on macOS) or `signtool` on the .exe.

## Gotchas

- Go 1.27 needs macOS 13+. `build.sh` exports `-mmacosx-version-min=13.0`, and `build/darwin/Info.plist` sets
  `LSMinimumSystemVersion` 13.0. Wails' default of 10.13 produces linker warnings and a misleading plist.
- `wails build` creates `web/wailsjs/` (bindings). It is git-ignored and unused; always pass `-skipbindings`.
- The `desktop` build tag is set by `wails build`. A plain `go build` produces the headless-only binary.
