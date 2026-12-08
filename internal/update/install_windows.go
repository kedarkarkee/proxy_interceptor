package update

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func locateInstall() (target, error) {
	exe, err := os.Executable()
	if err != nil {
		return target{}, err
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	if !strings.EqualFold(filepath.Ext(exe), ".exe") {
		return target{}, fmt.Errorf("unexpected executable %s", exe)
	}
	if err := checkWritable(filepath.Dir(exe)); err != nil {
		return target{}, fmt.Errorf("no permission to replace the app in %s (move it out of Program Files, e.g. to Documents)", filepath.Dir(exe))
	}
	return target{path: exe}, nil
}

// apply swaps the downloaded .exe in. Windows cannot overwrite a running
// executable but does allow renaming it, so the running one becomes .old.
func apply(t target, exePath, _ string) (func() error, error) {
	if err := swapInto(t.path, exePath); err != nil {
		return nil, err
	}
	return func() error {
		return exec.Command(t.path, relaunchArgs()...).Start()
	}, nil
}
