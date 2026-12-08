---
name: build-release
description: Build Proxy Interceptor release artifacts for macOS (universal .app/.dmg) and Windows (amd64/arm64) from a Mac, verify them, publish them to GitHub Releases (the self-update source), and relaunch the app. Use when asked to build, package, release, publish or ship.
---

# Build a release

1. **Preflight**
   ```sh
   gofmt -l . ; go vet ./... && go vet -tags desktop . && go test -race ./...
   command -v wails || ls "$(go env GOPATH)/bin/wails"    # else: go install github.com/wailsapp/wails/v2/cmd/wails@latest
   ```
2. **Build** (tests run again inside the script; it aborts on failure):
   ```sh
   VERSION=1.2.0 scripts/build.sh all      # or: mac | windows | cli
   ```
   Outputs in `dist/`: `Proxy Interceptor.app`, `ProxyInterceptor-<v>-macos.{dmg,zip}`,
   `ProxyInterceptor-<v>-windows-{amd64,arm64}.zip` (exe + README-QA.md), `cli/` (headless binaries).
   Delete artifacts from older versions in `dist/` so the user isn't confused.
3. **Verify the artifacts**
   ```sh
   lipo -archs "dist/Proxy Interceptor.app/Contents/MacOS/ProxyInterceptor"     # x86_64 arm64
   plutil -extract LSMinimumSystemVersion raw "dist/Proxy Interceptor.app/Contents/Info.plist"   # 13.0.0
   unzip -l dist/*windows-amd64.zip; file build/bin/*.exe                         # PE32+ GUI x86-64 / Aarch64
   ```
4. **Smoke-test the real app.** If the user's instance is running, quit it first with
   `osascript -e 'quit app "Proxy Interceptor"'`. Then:
   ```sh
   open "dist/Proxy Interceptor.app"; sleep 4
   curl -s http://127.0.0.1:8899/api/status | python3 -c 'import json,sys;d=json.load(sys.stdin);print(d["running"],d["port"],d["desktop"])'
   curl -s -o /dev/null -w '%{http_code}\n' -k -x http://127.0.0.1:8888 https://example.com/
   curl -s -X POST http://127.0.0.1:8899/api/clear >/dev/null    # remove your test request
   ```
5. **Report honestly:** Windows builds are cross-compiled and have not been run on Windows unless someone did
   so. Builds are unsigned (Gatekeeper/SmartScreen warnings; see `docs/BUILDING.md#signing-not-done-yet`).
6. Commit build-config changes (`wails.json`, `build/`, `scripts/`), never `dist/` or `build/bin/`.

# Publish to GitHub Releases (installed apps update from here)

Publishing is outward-facing and can't really be undone, because running apps start downloading at once.
**Ask the user before running it without `DRY_RUN`.**

1. Prerequisites: `gh auth status` works; the signing key exists (`go run ./scripts/release pubkey` matches
   `internal/update/pubkey.go`); the target repo is **public**; the tree is clean and pushed.
2. `VERSION=1.3.0 DRY_RUN=1 scripts/release.sh`. Check the asset list and notes it prints, and look at
   `dist/release/latest.json`.
3. With the user's OK: `VERSION=1.3.0 [NOTES_FILE=…] [UPDATE_REPO=owner/name] scripts/release.sh`.
4. Verify: `curl -sL https://github.com/<repo>/releases/latest/download/latest.json` shows the new version.
   An older installed build offers the update under Settings → Check for updates.
5. Never delete or replace assets of a published release. Fix a bad release with a newer version.
6. If the user wants to test the updater without publishing, use the local flow in `docs/BUILDING.md`
   ("Testing an update locally") with a temp copy of the app and ports 28888/28899.
