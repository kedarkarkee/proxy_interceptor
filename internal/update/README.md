# internal/update

**Purpose:** self-update from GitHub Releases without paid code signing. The app checks for a newer release,
and on request downloads it, verifies it, replaces itself and relaunches. Files the app downloads itself
get no quarantine flag (macOS) and no Mark-of-the-Web (Windows), so Gatekeeper and SmartScreen only warn
on the very first manual install.

**Used by:** `app.go` (creates the `Updater`, runs `CleanupOld` on start) and `internal/api/update.go`
(the `/api/update*` endpoints).
**Uses:** only the standard library, plus `ditto` and `xattr` on macOS.

## How a release is trusted
1. The app fetches `https://github.com/<Repo>/releases/latest/download/latest.json` and `latest.json.sig`.
   This is a plain download redirect, not the GitHub API, so there are no rate limits.
2. `latest.json.sig` is an **ed25519 signature over the exact manifest bytes**. The public key is compiled
   in (`pubkey.go`). The private key exists only on the release machine
   (`~/.proxy-interceptor/release-ed25519.key`).
3. The manifest lists one asset per platform with its size and SHA-256. The download must match both.

So whoever controls the GitHub repo still can't push an update without the signing key. **If the key is
lost**, existing installs can't verify new releases, and users must reinstall a build with a new key by hand.

## Files

| File | What it does |
|---|---|
| `manifest.go` | `Manifest` / `Asset` types (`latest.json`), `PlatformKey()` (`darwin`, `windows-amd64`, `windows-arm64`), `Sign` / `VerifyManifest`, and version helpers `IsRelease` and `Newer` (plain `x.y.z`, an optional leading `v`). |
| `updater.go` | `Updater`. `Repo` is set at build time via `-ldflags -X …update.Repo=owner/name`. `PROXY_INTERCEPTOR_UPDATE_URL` overrides the URL prefix (tests). `Run` checks 5 s after start, then every 6 h. `Check` fetches and verifies. `Install` downloads into a staging dir next to the install (same volume, so the swap is a rename), with progress. It then verifies size and hash, calls the platform `apply`, and returns a relaunch function. `Status` is what the UI shows. Updates are disabled for dev versions (not `x.y.z`), for builds without `Repo` (the message is `NoRepoReason`, which `main.go` overrides for `go install` builds), and without a public key. |
| `swap.go` | `swapInto`: renames current → `<path>.old`, then replacement → current, and rolls back on failure. `CleanupOld` removes `.old` copies and stale staging dirs at the next start. `relaunchArgs` keeps the original flags and adds `--after-update`, so the new process retries its ports while the old one exits and shows "Updated to …". |
| `install_darwin.go` | `locateInstall` finds the enclosing `.app` and refuses AppTranslocation (app run from Downloads without being moved), `/Volumes/…` (run from the dmg) and non-writable folders. The UI then shows a Download link instead. `apply` unzips with `ditto`, checks there is exactly one `.app` with an executable, strips `com.apple.quarantine`, swaps the bundle, and relaunches with `open -n <app> --args …`. |
| `install_windows.go` | The running `.exe` can be renamed but not overwritten. The swap moves it to `.old`, puts the new exe in place and starts it. Needs a writable folder (not `Program Files`). |
| `install_other.go` | Linux/other: installing is unsupported (checking still works). |
| `pubkey.go` | The release public key. Written by `go run ./scripts/release keygen`; don't edit by hand. |
| `update_test.go` | Version ordering, check with a fake GitHub (`/latest/download/*` redirect), bad signature rejected, disabled states, no release yet (404), swap and rollback, checksum mismatch rejected. |
| `update_darwin_test.go` | A real `ditto` zip installed over a fake `.app` (executable bit kept, `.old` left for cleanup), and `bundleFor` rejections. |

## Releasing
`scripts/release.sh` (see `docs/BUILDING.md`) builds, writes the manifest with `scripts/release`
(`manifest` subcommand), signs it, and publishes everything with `gh`.
