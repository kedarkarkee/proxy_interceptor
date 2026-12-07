//go:build !desktop

package main

// desktopAvailable is false in plain `go build` binaries; they always run headless.
const desktopAvailable = false

func runDesktop(a *app) error { return runHeadless(a) }
