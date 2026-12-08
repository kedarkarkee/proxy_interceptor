package update

import (
	"fmt"
	"os"
	"path/filepath"
)

// target is the thing being replaced: an .app bundle directory (macOS) or an
// .exe file (Windows).
type target struct {
	path string
}

// oldPath is where the previous version is parked until the next launch.
func oldPath(p string) string { return p + ".old" }

// swapInto moves replacement to current, parking the existing current at
// current.old. On failure the original is restored.
func swapInto(current, replacement string) error {
	old := oldPath(current)
	_ = os.RemoveAll(old) // leftover from a previous update
	if err := os.Rename(current, old); err != nil {
		return fmt.Errorf("could not move the current version aside: %w", err)
	}
	if err := os.Rename(replacement, current); err != nil {
		if rerr := os.Rename(old, current); rerr != nil {
			return fmt.Errorf("install failed (%v) and restoring the old version failed (%v): reinstall manually", err, rerr)
		}
		return fmt.Errorf("could not move the new version into place: %w", err)
	}
	return nil
}

// checkWritable reports whether files can be created in dir.
func checkWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".proxyinterceptor-write-test-")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

// CleanupOld removes the previous version parked by the last update. Safe to
// call on every start.
func CleanupOld() {
	t, err := locateInstall()
	if err != nil {
		return
	}
	_ = os.RemoveAll(oldPath(t.path))
	// Stale staging dirs from an interrupted update.
	matches, _ := filepath.Glob(filepath.Join(filepath.Dir(t.path), ".proxyinterceptor-update-*"))
	for _, m := range matches {
		_ = os.RemoveAll(m)
	}
}

// AfterUpdateFlag is passed to the relaunched app.
const AfterUpdateFlag = "--after-update"

// relaunchArgs keeps the current command-line flags (port, config dir, …) and
// marks the new process as freshly updated.
func relaunchArgs() []string {
	var out []string
	for _, a := range os.Args[1:] {
		if a != AfterUpdateFlag {
			out = append(out, a)
		}
	}
	return append(out, AfterUpdateFlag)
}
