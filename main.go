// Command proxy-interceptor is a desktop HTTP(S) debugging proxy for QA.
//
// By default it opens a native window (when built with the "desktop" tag via
// `wails build`). With --headless, or in builds without the desktop tag, it
// serves the same UI on http://127.0.0.1:<ui-port> and opens the browser.
package main

import (
	"flag"
	"fmt"
	"os"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	opts := appOptions{}
	flag.BoolVar(&opts.headless, "headless", false, "serve the UI in the browser instead of a native window")
	flag.IntVar(&opts.port, "port", 0, "proxy port (default: last used port, 8888 on first run)")
	flag.StringVar(&opts.uiAddr, "ui-addr", "127.0.0.1:8899", "address of the local UI/API server (loopback only)")
	flag.BoolVar(&opts.noBrowser, "no-browser", false, "headless: do not open the browser")
	flag.BoolVar(&opts.noAutostart, "no-autostart", false, "do not start the proxy at launch")
	flag.StringVar(&opts.configDir, "config-dir", "", "directory for the CA and settings (default: OS config dir)")
	flag.BoolVar(&opts.verbose, "v", false, "verbose logging to stderr")
	flag.BoolVar(&opts.afterUpdate, "after-update", false, "internal: set by the updater when relaunching the new version")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("proxy-interceptor", version)
		return
	}
	a, err := newApp(opts)
	if err != nil {
		fatal(err)
	}
	if opts.headless || !desktopAvailable {
		err = runHeadless(a)
	} else {
		err = runDesktop(a)
	}
	if err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "proxy-interceptor:", err)
	os.Exit(1)
}
