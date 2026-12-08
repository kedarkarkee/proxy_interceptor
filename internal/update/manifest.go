package update

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ManifestName and SignatureName are the release asset names the app looks for.
const (
	ManifestName  = "latest.json"
	SignatureName = "latest.json.sig"
)

// Manifest describes one release. It is published as latest.json on every
// GitHub release and signed (latest.json.sig) with the release key.
type Manifest struct {
	Version     string           `json:"version"` // semver without "v", e.g. "1.3.0"
	PublishedAt time.Time        `json:"publishedAt"`
	Notes       string           `json:"notes"`
	ReleaseURL  string           `json:"releaseUrl"`
	Assets      map[string]Asset `json:"assets"` // keyed by PlatformKey()
}

// Asset is the self-update payload for one platform.
type Asset struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"` // hex
	Size   int64  `json:"size"`
}

// PlatformKey returns the manifest asset key for this build:
// "darwin" (universal .app zip), "windows-amd64" or "windows-arm64" (.exe).
func PlatformKey() string { return platformKey(runtime.GOOS, runtime.GOARCH) }

func platformKey(goos, goarch string) string {
	if goos == "darwin" {
		return "darwin"
	}
	return goos + "-" + goarch
}

// VerifyManifest checks the detached signature over the exact manifest bytes
// and parses it.
func VerifyManifest(pub ed25519.PublicKey, manifest, sigB64 []byte) (*Manifest, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("updater has no valid public key")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigB64)))
	if err != nil {
		return nil, fmt.Errorf("bad signature encoding: %w", err)
	}
	if !ed25519.Verify(pub, manifest, sig) {
		return nil, errors.New("release signature does not match: refusing to update")
	}
	var m Manifest
	if err := json.Unmarshal(manifest, &m); err != nil {
		return nil, fmt.Errorf("bad manifest: %w", err)
	}
	if _, ok := parseVersion(m.Version); !ok {
		return nil, fmt.Errorf("bad manifest version %q", m.Version)
	}
	return &m, nil
}

// Sign returns the base64 signature for manifest bytes (used by the release tool).
func Sign(priv ed25519.PrivateKey, manifest []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, manifest))
}

// parseVersion parses "1.2.3" or "v1.2.3" (pre-release/build suffixes are not
// supported: release versions only).
func parseVersion(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// IsRelease reports whether v is a release version (so update checks apply).
func IsRelease(v string) bool { _, ok := parseVersion(v); return ok }

// Newer reports whether candidate is a higher version than current.
func Newer(candidate, current string) bool {
	a, ok1 := parseVersion(candidate)
	b, ok2 := parseVersion(current)
	if !ok1 || !ok2 {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}
