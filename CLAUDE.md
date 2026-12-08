# Proxy Interceptor — notes for Claude

Desktop HTTP(S) debugging proxy for QA (Go + Wails v2, plain-JS UI). Users are QA testing a Flutter app
whose Dio client sets `findProxy` and accepts any certificate, and sends an `X-QA-Device` header.
Read `docs/ARCHITECTURE.md` before structural changes.

## Commands
- `go test -race ./...` — must pass before every commit (`scripts/build.sh` also enforces it)
- `make e2e` — real Dart/Dio client (needs `dart`; run `dart pub get` in `test/dart_client` once)
- UI smoke: start headless on 18888/18899, then `cd test/ui && node smoke.mjs` (see skill `run-and-verify`)
- `scripts/build.sh mac|windows|cli|all` — artifacts in `dist/` (skill `build-release`)
- `VERSION=x.y.z [DRY_RUN=1] scripts/release.sh` — sign and publish to GitHub Releases (the self-update source).
  Publishing is outward-facing: always get the user's explicit go-ahead first.
- `gofmt -l .` must print nothing; `go vet ./...` and `go vet -tags desktop .` must be clean

## Conventions
- Module path is `github.com/kedarkarkee/proxy_interceptor` so QA can `go install …@latest` (headless build).
  Don't rename it, and keep `modulePath` in `main.go` in sync; `go.mod` must have no `replace` directives.
- Frontend is `web/static/{index.html,style.css,app.js}`: no framework, no build step, embedded via `go:embed`.
  Keep it that way, so building only ever needs Go plus Wails. DOM is built with the `h()` helper.
- All UI↔backend traffic is HTTP under `/api` (internal/api). Never add WebSocket/SSE: the Wails asset server
  can't upgrade. Live data comes from polling `/api/entries?epoch&since`.
- Store mutations go through `Store.Add/Update` (bumps `seq`). Never mutate an `Entry` outside `Update`, and
  never mutate committed body bytes.
- Desktop-only features (save dialog, clipboard, open URL) go through the `api.Desktop` interface. Headless
  returns 501, and the UI falls back to browser downloads or `navigator.clipboard`.
- A proxy must be transparent: forward requests unchanged. The exception is `Sec-WebSocket-Extensions`,
  stripped so frames are readable. Hop-by-hop handling is left to `httputil.ReverseProxy`.
- New behaviour needs a test: proxy features → `internal/proxy/*_test.go` (harness with httptest upstreams),
  API → `internal/api/api_test.go`, UI → a check in `test/ui/smoke.mjs`.
- Every package under `internal/` has a README.md describing each file. When you add, rename or
  substantially change a file, update that README (and `internal/README.md` for new packages) in the same commit.
- Commit after each working milestone, ending with the Co-Authored-By line.

## Gotchas learned the hard way
- Rows are absolutely positioned and re-rendered as traffic arrives: select on `mousedown`, not `click`, and
  use `.row.odd` instead of `:nth-child` for striping.
- `renderTable()` is debounced via requestAnimationFrame. UI tests must wait for the DOM state; never assert
  right after an action (this caused a flaky check once).
- `page.goto(..., {waitUntil:'networkidle0'})` never resolves because of polling; use `domcontentloaded`.
- Dart's `HttpClient` rejects non-ASCII header values (`FormatException` on `·`). Device names in tests must be ASCII.
- Dart only sends custom headers on inner requests, never on CONNECT; devices are identified per request.
- Shell args can't contain NUL: cURL export pipes binary bodies via `printf -- '…' |` (`--` because multipart
  bodies start with `--`).
- Screenshots of the desktop window fail without Screen Recording permission. To verify the window works,
  run the binary with `-v` and look for `ui request … host=wails` lines.
- Go 1.27 → macOS 13 minimum; keep `build/darwin/Info.plist` and the CGO flags in `build.sh` in sync.
- `wails build` without `-skipbindings` generates `web/wailsjs/` (git-ignored, unused).
- Self-update trusts only manifests signed by `~/.proxy-interceptor/release-ed25519.key` (public half in
  `internal/update/pubkey.go`). Never regenerate the key or edit `pubkey.go` without the user's agreement: installed
  apps would reject every later release. Never print, copy or commit the private key.
- Test updates locally with `PROXY_INTERCEPTOR_UPDATE_URL` and `scripts/release manifest -base-url`, using an app
  copied into a temp dir (see docs/BUILDING.md). Never run an update against the user's installed app.
- The user's real config lives in `~/Library/Application Support/ProxyInterceptor`. Use `--config-dir $(mktemp -d)`
  and non-default ports (18888/18899, 28888/28899) for experiments, and clean up test data you add to a
  running instance (`POST /api/clear`, `POST /api/clients/clear`).
