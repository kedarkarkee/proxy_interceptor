package main

import (
	"testing"

	"github.com/kedarkarkee/proxy_interceptor/internal/update"
)

func TestVersionFromModule(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"v1.0.1", "1.0.1", true},
		{"v1.0.2-0.20261208052212-3333a3f1c0de+dirty", "1.0.2-0.20261208052212-3333a3f1c0de+dirty", true},
		{"(devel)", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		got, ok := versionFromModule(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("versionFromModule(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
	// A tagged `go install` build counts as a release; a local pseudo-version doesn't.
	if !update.IsRelease("1.0.1") || update.IsRelease("1.0.2-0.20261208052212-3333a3f1c0de") {
		t.Error("IsRelease misclassifies go install versions")
	}
}
