#!/usr/bin/env bash
# Builds every release artifact from macOS into dist/.
#   scripts/build.sh            # all targets
#   scripts/build.sh mac        # macOS .app/.dmg only
#   scripts/build.sh windows    # Windows .exe/.zip only
#   scripts/build.sh cli        # headless CLI binaries only
# Version: VERSION env var, else `git describe`, else 0.1.0-dev.
# Self-update source: UPDATE_REPO=owner/name, else the GitHub `origin` remote.
# Builds without a repo, or with a non-semver version, have updates disabled.
set -euo pipefail
cd "$(dirname "$0")/.."

WAILS="${WAILS:-$(command -v wails || echo "$(go env GOPATH)/bin/wails")}"
VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo 0.1.0-dev)}"
if [ -z "${UPDATE_REPO:-}" ]; then
  UPDATE_REPO=$(git remote get-url origin 2>/dev/null | sed -nE 's#^(https://|git@)github\.com[:/]([^/]+/[^/]+)$#\2#p' | sed 's/\.git$//')
fi
LDFLAGS="-s -w -X main.version=${VERSION} -X github.com/kedarkarkee/proxy_interceptor/internal/update.Repo=${UPDATE_REPO}"
TARGET="${1:-all}"
DIST=dist
mkdir -p "$DIST"
# Go 1.27 needs macOS 13+; align the C side so the linker doesn't warn.
export MACOSX_DEPLOYMENT_TARGET=13.0
export CGO_CFLAGS="-mmacosx-version-min=13.0" CGO_LDFLAGS="-mmacosx-version-min=13.0"

echo "==> version ${VERSION}, updates from ${UPDATE_REPO:-<none: self-update disabled>}"
go test ./... >/dev/null
echo "==> tests passed"

build_mac() {
  echo "==> macOS universal app"
  "$WAILS" build -platform darwin/universal -skipbindings -clean -ldflags "$LDFLAGS" >/dev/null
  local app="build/bin/Proxy Interceptor.app"
  rm -rf "$DIST/Proxy Interceptor.app" "$DIST"/ProxyInterceptor-*-macos.*
  cp -R "$app" "$DIST/"
  ditto -c -k --keepParent "$app" "$DIST/ProxyInterceptor-${VERSION}-macos.zip"
  local stage; stage=$(mktemp -d)
  cp -R "$app" "$stage/"
  ln -s /Applications "$stage/Applications"
  hdiutil create -quiet -volname "Proxy Interceptor" -srcfolder "$stage" -ov -format UDZO \
    "$DIST/ProxyInterceptor-${VERSION}-macos.dmg"
  rm -rf "$stage"
}

build_windows() {
  echo "==> Windows amd64 + arm64"
  "$WAILS" build -platform windows/amd64,windows/arm64 -skipbindings -ldflags "$LDFLAGS" >/dev/null
  for arch in amd64 arm64; do
    local exe="build/bin/ProxyInterceptor-${arch}.exe"
    local out="$DIST/ProxyInterceptor-${VERSION}-windows-${arch}"
    rm -rf "$out" "$out.zip" "$out.exe"; mkdir -p "$out"
    cp "$exe" "$out.exe" # bare exe: the self-update asset
    cp "$exe" "$out/ProxyInterceptor.exe"
    cp docs/QA_GUIDE.md "$out/README-QA.md" 2>/dev/null || true
    (cd "$DIST" && zip -qr "$(basename "$out").zip" "$(basename "$out")")
    rm -rf "$out"
  done
}

build_cli() {
  echo "==> headless CLI binaries (pure Go, no webview)"
  for t in darwin/arm64 darwin/amd64 windows/amd64 windows/arm64 linux/amd64 linux/arm64; do
    local os=${t%/*} arch=${t#*/} ext=""
    [ "$os" = windows ] && ext=.exe
    CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "$LDFLAGS" \
      -o "$DIST/cli/proxy-interceptor-${os}-${arch}${ext}" .
  done
}

case "$TARGET" in
  mac) build_mac ;;
  windows) build_windows ;;
  cli) build_cli ;;
  all) build_mac; build_windows; build_cli ;;
  *) echo "unknown target $TARGET"; exit 2 ;;
esac
echo "==> artifacts in $DIST/"
ls -lh "$DIST" | sed 1d
