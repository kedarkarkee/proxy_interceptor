package update

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestInstallDarwinBundle runs the real macOS path: ditto-zipped .app is
// downloaded, verified, extracted and swapped in.
func TestInstallDarwinBundle(t *testing.T) {
	src := t.TempDir()
	mkApp := func(root, content string) string {
		app := filepath.Join(root, "Proxy Interceptor.app")
		os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755)
		os.WriteFile(filepath.Join(app, "Contents", "MacOS", "ProxyInterceptor"), []byte(content), 0o755)
		return app
	}
	newApp := mkApp(src, "#!/bin/sh\necho v2\n")
	zip := filepath.Join(src, "update.zip")
	if out, err := exec.Command("ditto", "-c", "-k", "--keepParent", newApp, zip).CombinedOutput(); err != nil {
		t.Fatalf("ditto: %v %s", err, out)
	}
	payload, _ := os.ReadFile(zip)
	f := newFakeRelease(t, "1.3.0", payload, nil)

	installDir := t.TempDir()
	cur := mkApp(installDir, "v1")
	u := newUpdater("1.2.0", false, f.base(), f.pub, func() (target, error) {
		return bundleFor(filepath.Join(cur, "Contents", "MacOS", "ProxyInterceptor"))
	})
	if st := u.Status(); st.InstallBlocker != "" {
		t.Fatalf("unexpected blocker: %s", st.InstallBlocker)
	}
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	relaunch, err := u.Install(context.Background())
	if err != nil || relaunch == nil {
		t.Fatalf("install: %v", err)
	}
	bin := filepath.Join(cur, "Contents", "MacOS", "ProxyInterceptor")
	b, _ := os.ReadFile(bin)
	if !strings.Contains(string(b), "echo v2") {
		t.Fatalf("bundle not replaced: %q", b)
	}
	if fi, _ := os.Stat(bin); fi.Mode()&0o111 == 0 {
		t.Fatal("executable bit lost")
	}
	if _, err := os.Stat(oldPath(cur)); err != nil {
		t.Fatal("old bundle not parked")
	}
	if st := u.Status(); st.State != StateRestarting || st.Downloaded != int64(len(payload)) {
		t.Fatalf("status: %+v", st)
	}
}

func TestBundleForRejects(t *testing.T) {
	for _, exe := range []string{
		"/usr/local/bin/proxy-interceptor",
		"/private/var/folders/x/AppTranslocation/ABC/d/Proxy Interceptor.app/Contents/MacOS/ProxyInterceptor",
		"/Volumes/Proxy Interceptor/Proxy Interceptor.app/Contents/MacOS/ProxyInterceptor",
	} {
		if _, err := bundleFor(exe); err == nil {
			t.Errorf("%s should not be updatable", exe)
		}
	}
}
