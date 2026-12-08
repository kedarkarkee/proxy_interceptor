// Package update checks GitHub Releases for a newer version and installs it in
// place (macOS .app bundle, Windows .exe), then relaunches the app.
//
// Release layout (produced by scripts/release.sh): every GitHub release has
// latest.json (Manifest) and latest.json.sig (ed25519 over the exact bytes),
// plus the platform payloads listed in the manifest. The app fetches
// https://github.com/<Repo>/releases/latest/download/latest.json, a plain
// download URL, so it is not subject to GitHub API rate limits.
package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Repo is the public GitHub "owner/name" that hosts releases. Set at build
// time: -ldflags "-X github.com/kedarkarkee/proxy_interceptor/internal/update.Repo=owner/name".
// Empty disables update checks.
var Repo = ""

// EnvBaseURL overrides where latest.json is fetched from (a URL prefix; the
// manifest is <prefix>/latest.json). Used by tests.
const EnvBaseURL = "PROXY_INTERCEPTOR_UPDATE_URL"

// NoRepoReason is shown when the build has no release repository (Repo unset),
// e.g. builds made with `go install`, which main.go explains instead.
var NoRepoReason = "no release repository configured in this build"

// CheckInterval is how often the background loop re-checks.
const CheckInterval = 6 * time.Hour

// State of an install in progress.
const (
	StateIdle        = "idle"
	StateDownloading = "downloading"
	StateInstalling  = "installing"
	StateRestarting  = "restarting"
)

// Status is what the UI shows.
type Status struct {
	Current        string    `json:"current"`
	Enabled        bool      `json:"enabled"`
	DisabledReason string    `json:"disabledReason,omitempty"`
	Latest         string    `json:"latest,omitempty"`
	Available      bool      `json:"available"`
	Notes          string    `json:"notes,omitempty"`
	ReleaseURL     string    `json:"releaseUrl,omitempty"`
	PublishedAt    time.Time `json:"publishedAt,omitempty"`
	CanInstall     bool      `json:"canInstall"`
	InstallBlocker string    `json:"installBlocker,omitempty"` // why one-click install is not possible
	Checking       bool      `json:"checking"`
	LastChecked    time.Time `json:"lastChecked,omitempty"`
	Error          string    `json:"error,omitempty"`
	State          string    `json:"state"`
	Downloaded     int64     `json:"downloaded"`
	Total          int64     `json:"total"`
	JustUpdated    bool      `json:"justUpdated,omitempty"` // first run after an update
}

// Updater is safe for concurrent use.
type Updater struct {
	current string
	baseURL string
	pub     ed25519.PublicKey
	client  *http.Client
	locate  func() (target, error) // current install; replaceable in tests

	mu     sync.Mutex
	st     Status
	latest *Manifest
}

// New creates an updater for the running version. justUpdated marks the first
// launch after an update (the --after-update flag).
func New(current string, justUpdated bool) *Updater {
	return newUpdater(current, justUpdated, baseURL(), publicKey(), locateInstall)
}

func newUpdater(current string, justUpdated bool, base string, pub ed25519.PublicKey, locate func() (target, error)) *Updater {
	u := &Updater{
		current: current,
		baseURL: base,
		pub:     pub,
		client:  &http.Client{Timeout: 10 * time.Minute},
		locate:  locate,
	}
	u.st = Status{Current: current, State: StateIdle, JustUpdated: justUpdated}
	switch {
	case !IsRelease(current):
		u.st.DisabledReason = "development build: updates are only checked in release builds"
	case u.baseURL == "":
		u.st.DisabledReason = NoRepoReason
	case len(u.pub) != ed25519.PublicKeySize:
		u.st.DisabledReason = "no release public key in this build"
	default:
		u.st.Enabled = true
	}
	if _, err := u.locate(); err != nil {
		u.st.InstallBlocker = err.Error()
	}
	return u
}

func baseURL() string {
	if v := strings.TrimRight(os.Getenv(EnvBaseURL), "/"); v != "" {
		return v
	}
	if Repo == "" {
		return ""
	}
	return "https://github.com/" + Repo + "/releases/latest/download"
}

func publicKey() ed25519.PublicKey {
	b, err := base64.StdEncoding.DecodeString(PublicKeyB64)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil
	}
	return ed25519.PublicKey(b)
}

// Status returns a snapshot.
func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.st
}

// Run checks shortly after start and then every CheckInterval until ctx ends.
func (u *Updater) Run(ctx context.Context) {
	if !u.Status().Enabled {
		return
	}
	t := time.NewTimer(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_ = u.Check(ctx)
			t.Reset(CheckInterval)
		}
	}
}

// Check fetches and verifies the latest manifest.
func (u *Updater) Check(ctx context.Context) error {
	u.mu.Lock()
	if !u.st.Enabled {
		u.mu.Unlock()
		return errors.New(u.st.DisabledReason)
	}
	if u.st.Checking {
		u.mu.Unlock()
		return nil
	}
	u.st.Checking = true
	u.mu.Unlock()

	m, err := u.fetchManifest(ctx)

	u.mu.Lock()
	defer u.mu.Unlock()
	u.st.Checking = false
	u.st.LastChecked = time.Now()
	if err != nil {
		u.st.Error = err.Error()
		return err
	}
	u.st.Error = ""
	u.latest = m
	u.st.Latest = m.Version
	u.st.Notes = m.Notes
	u.st.ReleaseURL = m.ReleaseURL
	u.st.PublishedAt = m.PublishedAt
	u.st.Available = Newer(m.Version, u.current)
	_, hasAsset := m.Assets[PlatformKey()]
	u.st.CanInstall = u.st.Available && hasAsset && u.st.InstallBlocker == ""
	if u.st.Available && !hasAsset && u.st.InstallBlocker == "" {
		u.st.InstallBlocker = "this release has no update package for " + PlatformKey()
	}
	return nil
}

func (u *Updater) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ProxyInterceptor/"+u.current)
	ctx2, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := u.client.Do(req.WithContext(ctx2))
	if err != nil {
		return nil, fmt.Errorf("could not reach the update server: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errors.New("no published release found yet")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("update server returned %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

func (u *Updater) fetchManifest(ctx context.Context) (*Manifest, error) {
	body, err := u.get(ctx, u.baseURL+"/"+ManifestName, 1<<20)
	if err != nil {
		return nil, err
	}
	sig, err := u.get(ctx, u.baseURL+"/"+SignatureName, 4096)
	if err != nil {
		return nil, fmt.Errorf("signature: %w", err)
	}
	return VerifyManifest(u.pub, body, sig)
}

// Install downloads and verifies the update, swaps it into place and returns a
// function that starts the new version. The caller must then quit the app.
func (u *Updater) Install(ctx context.Context) (relaunch func() error, err error) {
	u.mu.Lock()
	if !u.st.CanInstall || u.latest == nil {
		reason := u.st.InstallBlocker
		if reason == "" {
			reason = "no update available"
		}
		u.mu.Unlock()
		return nil, errors.New(reason)
	}
	if u.st.State != StateIdle {
		u.mu.Unlock()
		return nil, errors.New("an update is already in progress")
	}
	asset := u.latest.Assets[PlatformKey()]
	u.st.State, u.st.Downloaded, u.st.Total, u.st.Error = StateDownloading, 0, asset.Size, ""
	u.mu.Unlock()

	fail := func(err error) (func() error, error) {
		u.mu.Lock()
		u.st.State = StateIdle
		u.st.Error = err.Error()
		u.mu.Unlock()
		return nil, err
	}

	t, err := u.locate()
	if err != nil {
		return fail(err)
	}
	// Stage next to the install so the final rename never crosses volumes.
	staging, err := os.MkdirTemp(filepath.Dir(t.path), ".proxyinterceptor-update-")
	if err != nil {
		return fail(fmt.Errorf("cannot write next to the app: %w", err))
	}
	defer os.RemoveAll(staging)

	file := filepath.Join(staging, filepath.Base(asset.Name))
	if err := u.download(ctx, asset, file); err != nil {
		return fail(err)
	}
	u.mu.Lock()
	u.st.State = StateInstalling
	u.mu.Unlock()
	relaunch, err = apply(t, file, staging)
	if err != nil {
		return fail(err)
	}
	u.mu.Lock()
	u.st.State = StateRestarting
	u.mu.Unlock()
	return relaunch, nil
}

type progressWriter struct {
	u *Updater
	n int64
}

func (p *progressWriter) Write(b []byte) (int, error) {
	p.n += int64(len(b))
	p.u.mu.Lock()
	p.u.st.Downloaded = p.n
	p.u.mu.Unlock()
	return len(b), nil
}

func (u *Updater) download(ctx context.Context, a Asset, dst string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "ProxyInterceptor/"+u.current)
	resp, err := u.client.Do(req)
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed: %s", resp.Status)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	h := sha256.New()
	limit := a.Size + 1
	if a.Size <= 0 {
		limit = 1 << 30
	}
	n, err := io.Copy(io.MultiWriter(f, h, &progressWriter{u: u}), io.LimitReader(resp.Body, limit))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	if a.Size > 0 && n != a.Size {
		return fmt.Errorf("download size mismatch: got %d bytes, expected %d", n, a.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, a.SHA256) {
		return errors.New("downloaded file does not match the signed checksum: refusing to install")
	}
	return nil
}
