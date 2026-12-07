# Building and testing

## Prerequisites (macOS build machine)

| Tool | Why | Install |
|---|---|---|
| Go 1.27+ | everything | `brew install go` |
| Xcode command-line tools | macOS desktop build (CGO, `hdiutil`, `lipo`) | `xcode-select --install` |
| Wails v2 CLI | desktop packaging (.app, Windows .exe with icon/manifest) | `go install github.com/wailsapp/wails/v2/cmd/wails@latest` |
| Dart SDK (optional) | `make e2e` | via Flutter/FVM |
| Node 18+ and Chrome/Brave/Edge (optional) | `make ui-smoke` | |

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
make icon           # regenerate build/appicon.png from scripts/genicon
```

`scripts/build.sh` runs `go test ./...` first and aborts on failure. The version comes from `VERSION=…`,
else from `git describe`.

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

## Release checklist

1. `make test && make e2e`, then run the UI smoke test.
2. `VERSION=1.2.0 make dist`
3. Quick check: open `dist/Proxy Interceptor.app`, run `curl -k -x http://127.0.0.1:8888 https://example.com`,
   and confirm the request shows up.
4. Ship the `.dmg` and the Windows zips. Each Windows zip contains `README-QA.md`, a copy of `docs/QA_GUIDE.md`.

## Signing (not done yet)

The builds are unsigned, so Gatekeeper and SmartScreen warn on first launch (workarounds are in the QA guide).
To remove the warnings:
- **macOS:** a Developer ID Application certificate, then `codesign --deep --options runtime` followed by
  `xcrun notarytool submit … --wait` and `xcrun stapler staple` on the .app/.dmg.
- **Windows:** an Authenticode certificate, then `osslsigncode` (runs on macOS) or `signtool` on the .exe.

## Gotchas

- Go 1.27 needs macOS 13+. `build.sh` exports `-mmacosx-version-min=13.0`, and `build/darwin/Info.plist` sets
  `LSMinimumSystemVersion` 13.0. Wails' default of 10.13 produces linker warnings and a misleading plist.
- `wails build` creates `web/wailsjs/` (bindings). It is git-ignored and unused; always pass `-skipbindings`.
- The `desktop` build tag is set by `wails build`. A plain `go build` produces the headless-only binary.
