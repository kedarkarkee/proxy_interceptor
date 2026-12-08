#!/usr/bin/env bash
# Publishes a release to GitHub Releases, which installed apps update from.
#
#   VERSION=1.3.0 scripts/release.sh               # build, sign, publish
#   VERSION=1.3.0 DRY_RUN=1 scripts/release.sh     # build and sign only; nothing is uploaded
#
# Env:
#   VERSION       required, plain semver (1.3.0)
#   UPDATE_REPO   owner/name of the PUBLIC GitHub repo hosting releases (default: the GitHub origin remote)
#   NOTES_FILE    release notes (default: commit subjects since the previous tag)
#   ALLOW_DIRTY=1 allow uncommitted changes (not recommended)
#   RELEASE_KEY   signing key path (default ~/.proxy-interceptor/release-ed25519.key)
#
# Needs: gh (brew install gh && gh auth login) unless DRY_RUN=1, and the signing key.
set -euo pipefail
cd "$(dirname "$0")/.."

die() { echo "release: $*" >&2; exit 1; }

V="${VERSION:-}"
[[ "$V" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "set VERSION=x.y.z (got '${V}')"
TAG="v$V"
if [ -z "${UPDATE_REPO:-}" ]; then
  UPDATE_REPO=$(git remote get-url origin 2>/dev/null | sed -nE 's#^(https://|git@)github\.com[:/]([^/]+/[^/]+)$#\2#p' | sed 's/\.git$//')
fi
[ -n "$UPDATE_REPO" ] || die "set UPDATE_REPO=owner/name (no GitHub origin remote found)"
export UPDATE_REPO VERSION="$V"

if [ -z "${ALLOW_DIRTY:-}" ] && [ -n "$(git status --porcelain)" ]; then
  die "working tree has uncommitted changes (commit them, or ALLOW_DIRTY=1)"
fi
git rev-parse -q --verify "refs/tags/$TAG" >/dev/null && die "tag $TAG already exists locally"

# The signing key must match the public key compiled into the app.
have=$(go run ./scripts/release pubkey) || die "no signing key (go run ./scripts/release keygen)"
want=$(sed -nE 's/^var PublicKeyB64 = "(.*)"$/\1/p' internal/update/pubkey.go)
[ "$have" = "$want" ] || die "signing key does not match internal/update/pubkey.go"

if [ -z "${DRY_RUN:-}" ]; then
  command -v gh >/dev/null || die "gh not installed (brew install gh && gh auth login)"
  gh auth status >/dev/null 2>&1 || die "gh is not logged in (gh auth login)"
  gh release view "$TAG" --repo "$UPDATE_REPO" >/dev/null 2>&1 && die "release $TAG already exists on $UPDATE_REPO"
fi

echo "==> go test -race ./..."
go test -race ./... >/dev/null

scripts/build.sh mac
scripts/build.sh windows

D=dist
MAC_ZIP="$D/ProxyInterceptor-$V-macos.zip"
MAC_DMG="$D/ProxyInterceptor-$V-macos.dmg"
WIN_AMD="$D/ProxyInterceptor-$V-windows-amd64"
WIN_ARM="$D/ProxyInterceptor-$V-windows-arm64"
for f in "$MAC_ZIP" "$MAC_DMG" "$WIN_AMD.zip" "$WIN_ARM.zip" "$WIN_AMD.exe" "$WIN_ARM.exe"; do
  [ -f "$f" ] || die "missing artifact $f"
done

OUT="$D/release"
rm -rf "$OUT"; mkdir -p "$OUT"
NOTES="$OUT/notes.md"
if [ -n "${NOTES_FILE:-}" ]; then
  cp "$NOTES_FILE" "$NOTES"
else
  prev=$(git describe --tags --abbrev=0 --match 'v[0-9]*' 2>/dev/null || true)
  git log --no-merges --format='- %s' ${prev:+"$prev"..HEAD} > "$NOTES"
fi

# The app downloads: darwin → the .zip (the .dmg is for first installs), Windows → the bare .exe.
go run ./scripts/release manifest -version "$V" -repo "$UPDATE_REPO" -notes-file "$NOTES" -out "$OUT" \
  darwin="$MAC_ZIP" windows-amd64="$WIN_AMD.exe" windows-arm64="$WIN_ARM.exe"

ASSETS=("$MAC_DMG" "$MAC_ZIP" "$WIN_AMD.zip" "$WIN_ARM.zip" "$WIN_AMD.exe" "$WIN_ARM.exe"
        "$OUT/latest.json" "$OUT/latest.json.sig")

if [ -n "${DRY_RUN:-}" ]; then
  echo "==> DRY_RUN: would publish $TAG to https://github.com/$UPDATE_REPO with:"
  ls -lh "${ASSETS[@]}" | awk '{print "    " $5 "\t" $NF}'
  echo "    notes:"; sed 's/^/      /' "$NOTES"
  exit 0
fi

# Tag this commit when releasing from the source repo itself; a releases-only repo tags its default branch.
target=()
origin=$(git remote get-url origin 2>/dev/null || true)
if [[ "$origin" == *"github.com"*"$UPDATE_REPO"* ]]; then
  git branch -r --contains HEAD | grep -q . || die "HEAD is not pushed to origin (git push first)"
  target=(--target "$(git rev-parse HEAD)")
fi

# Draft first, publish once every asset is uploaded, so clients never see a manifest without its files.
echo "==> creating draft release $TAG on $UPDATE_REPO"
gh release create "$TAG" --repo "$UPDATE_REPO" --draft --title "Proxy Interceptor $V" \
  --notes-file "$NOTES" "${target[@]}" "${ASSETS[@]}"
gh release edit "$TAG" --repo "$UPDATE_REPO" --draft=false --latest
echo "==> published https://github.com/$UPDATE_REPO/releases/tag/$TAG"
