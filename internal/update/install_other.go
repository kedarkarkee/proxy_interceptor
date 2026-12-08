//go:build !darwin && !windows

package update

import "errors"

func locateInstall() (target, error) {
	return target{}, errors.New("one-click update is only available on macOS and Windows: download from the release page")
}

func apply(target, string, string) (func() error, error) {
	return nil, errors.New("not supported on this platform")
}
