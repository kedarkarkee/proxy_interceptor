package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"1.2.4", "1.2.3", true}, {"1.10.0", "1.9.9", true}, {"2.0.0", "1.99.99", true},
		{"1.2.3", "1.2.3", false}, {"1.2.2", "1.2.3", false}, {"v1.3.0", "1.2.0", true},
		{"1.3.0", "dev", false}, {"garbage", "1.0.0", false}, {"1.3", "1.2.0", false},
	}
	for _, c := range cases {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q,%q)=%v", c.a, c.b, got)
		}
	}
	if IsRelease("0205bb6-dirty") || !IsRelease("0.1.0") {
		t.Error("IsRelease wrong")
	}
	if platformKey("darwin", "arm64") != "darwin" || platformKey("windows", "arm64") != "windows-arm64" {
		t.Error("platformKey wrong")
	}
}

type fakeRelease struct {
	srv       *httptest.Server
	priv      ed25519.PrivateKey
	pub       ed25519.PublicKey
	manifest  []byte
	sig       string
	payload   []byte
	tamperSig bool
}

// newFakeRelease serves a GitHub-like release: /latest/download/* redirects to
// /download/v<ver>/*, as github.com does.
func newFakeRelease(t *testing.T, version string, payload []byte, mutate func(*Manifest)) *fakeRelease {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	f := &fakeRelease{priv: priv, pub: pub, payload: payload}
	mux := http.NewServeMux()
	f.srv = httptest.NewServer(mux)
	sum := sha256.Sum256(payload)
	m := Manifest{Version: version, Notes: "Fixes", ReleaseURL: f.srv.URL + "/tag", Assets: map[string]Asset{
		PlatformKey(): {Name: "payload.bin", URL: f.srv.URL + "/download/v" + version + "/payload.bin", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(payload))},
	}}
	if mutate != nil {
		mutate(&m)
	}
	f.manifest, _ = json.Marshal(m)
	f.sig = Sign(priv, f.manifest)
	mux.HandleFunc("/latest/download/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/download/v"+version+"/"+filepath.Base(r.URL.Path), http.StatusFound)
	})
	mux.HandleFunc("/download/", func(w http.ResponseWriter, r *http.Request) {
		switch filepath.Base(r.URL.Path) {
		case ManifestName:
			w.Write(f.manifest)
		case SignatureName:
			if f.tamperSig {
				w.Write([]byte(Sign(priv, []byte("something else"))))
				return
			}
			w.Write([]byte(f.sig))
		case "payload.bin":
			w.Write(f.payload)
		default:
			http.NotFound(w, r)
		}
	})
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeRelease) base() string { return f.srv.URL + "/latest/download" }

func noInstall() (target, error) { return target{}, os.ErrPermission }

func TestCheckAvailable(t *testing.T) {
	f := newFakeRelease(t, "1.3.0", []byte("x"), nil)
	u := newUpdater("1.2.0", false, f.base(), f.pub, func() (target, error) { return target{path: t.TempDir()}, nil })
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := u.Status()
	if !st.Available || st.Latest != "1.3.0" || !st.CanInstall || st.Notes != "Fixes" || st.LastChecked.IsZero() {
		t.Fatalf("status: %+v", st)
	}
	// Same version: nothing to do.
	u2 := newUpdater("1.3.0", false, f.base(), f.pub, noInstall)
	u2.Check(context.Background())
	if u2.Status().Available {
		t.Fatal("same version reported as update")
	}
	// Can't write next to the app: available but not installable, with a reason.
	u3 := newUpdater("1.0.0", false, f.base(), f.pub, noInstall)
	u3.Check(context.Background())
	if st := u3.Status(); !st.Available || st.CanInstall || st.InstallBlocker == "" {
		t.Fatalf("blocked status: %+v", st)
	}
}

func TestCheckRejectsBadSignature(t *testing.T) {
	f := newFakeRelease(t, "9.9.9", []byte("evil"), nil)
	f.tamperSig = true
	u := newUpdater("1.0.0", false, f.base(), f.pub, noInstall)
	if err := u.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("expected signature error, got %v", err)
	}
	if st := u.Status(); st.Available || st.Error == "" {
		t.Fatalf("tampered release must not be offered: %+v", st)
	}
	// Right signature, wrong key compiled in.
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	f.tamperSig = false
	u2 := newUpdater("1.0.0", false, f.base(), other, noInstall)
	if err := u2.Check(context.Background()); err == nil {
		t.Fatal("manifest signed by another key accepted")
	}
}

func TestDisabledStates(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	for _, c := range []struct {
		ver, base string
		pub       ed25519.PublicKey
	}{{"dev", "http://x", pub}, {"1.0.0", "", pub}, {"1.0.0", "http://x", nil}} {
		u := newUpdater(c.ver, false, c.base, c.pub, noInstall)
		if st := u.Status(); st.Enabled || st.DisabledReason == "" {
			t.Errorf("%+v should be disabled", c)
		}
		if err := u.Check(context.Background()); err == nil {
			t.Error("check on disabled updater should error")
		}
	}
}

func TestNoRelease404(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	u := newUpdater("1.0.0", false, srv.URL, pub, noInstall)
	if err := u.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "no published release") {
		t.Fatalf("got %v", err)
	}
}

func TestSwapInto(t *testing.T) {
	dir := t.TempDir()
	cur := filepath.Join(dir, "App.exe")
	repl := filepath.Join(dir, "new.exe")
	os.WriteFile(cur, []byte("v1"), 0o755)
	os.WriteFile(repl, []byte("v2"), 0o755)
	os.WriteFile(oldPath(cur), []byte("v0"), 0o755) // leftover from an earlier update
	if err := swapInto(cur, repl); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(cur); string(b) != "v2" {
		t.Fatalf("current = %q", b)
	}
	if b, _ := os.ReadFile(oldPath(cur)); string(b) != "v1" {
		t.Fatalf("old = %q", b)
	}
	// Missing replacement: original restored.
	if err := swapInto(cur, filepath.Join(dir, "missing")); err == nil {
		t.Fatal("expected error")
	}
	if b, _ := os.ReadFile(cur); string(b) != "v2" {
		t.Fatalf("rollback failed, current = %q", b)
	}
}

func TestInstallRejectsChecksumMismatch(t *testing.T) {
	f := newFakeRelease(t, "1.3.0", []byte("real payload"), nil)
	f.payload = []byte("swapped payload!") // served bytes differ from the signed checksum
	dir := t.TempDir()
	app := filepath.Join(dir, "App.exe")
	os.WriteFile(app, []byte("v1"), 0o755)
	u := newUpdater("1.2.0", false, f.base(), f.pub, func() (target, error) { return target{path: app}, nil })
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Install(context.Background()); err == nil {
		t.Fatal("install accepted a payload that does not match the checksum")
	}
	if b, _ := os.ReadFile(app); string(b) != "v1" {
		t.Fatal("app was modified despite failed verification")
	}
	if st := u.Status(); st.State != StateIdle || st.Error == "" {
		t.Fatalf("status after failure: %+v", st)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, ".proxyinterceptor-update-*")); len(m) != 0 {
		t.Fatal("staging dir not cleaned up")
	}
}
