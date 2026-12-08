package update

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// locateInstall finds the .app bundle containing the running binary.
func locateInstall() (target, error) {
	exe, err := os.Executable()
	if err != nil {
		return target{}, err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return bundleFor(exe)
}

func bundleFor(exe string) (target, error) {
	macos := filepath.Dir(exe)
	contents := filepath.Dir(macos)
	bundle := filepath.Dir(contents)
	if filepath.Base(macos) != "MacOS" || filepath.Base(contents) != "Contents" || !strings.HasSuffix(bundle, ".app") {
		return target{}, errors.New("not running from an app bundle (command-line build): download new versions from the release page")
	}
	if strings.Contains(bundle, "/AppTranslocation/") || strings.HasPrefix(bundle, "/Volumes/") {
		return target{}, errors.New("move Proxy Interceptor to the Applications folder to enable one-click updates")
	}
	if err := checkWritable(filepath.Dir(bundle)); err != nil {
		return target{}, fmt.Errorf("no permission to replace the app in %s: download the update manually", filepath.Dir(bundle))
	}
	return target{path: bundle}, nil
}

// apply extracts the downloaded .app zip (with ditto, which preserves
// permissions, symlinks and signatures), swaps it in, and returns a relaunch
// function.
func apply(t target, zipPath, staging string) (func() error, error) {
	out := filepath.Join(staging, "extracted")
	if b, err := exec.Command("ditto", "-x", "-k", zipPath, out).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("could not unpack the update: %v: %s", err, b)
	}
	apps, _ := filepath.Glob(filepath.Join(out, "*.app"))
	if len(apps) != 1 {
		return nil, errors.New("update package does not contain exactly one .app")
	}
	newApp := apps[0]
	bins, _ := filepath.Glob(filepath.Join(newApp, "Contents", "MacOS", "*"))
	if len(bins) == 0 {
		return nil, errors.New("update package is missing the app binary")
	}
	// Files we downloaded ourselves are not quarantined, but be defensive.
	_ = exec.Command("xattr", "-dr", "com.apple.quarantine", newApp).Run()
	if err := swapInto(t.path, newApp); err != nil {
		return nil, err
	}
	return func() error {
		// -n: start a new instance even though this one is still running.
		return exec.Command("open", append([]string{"-n", t.path, "--args"}, relaunchArgs()...)...).Start()
	}, nil
}
