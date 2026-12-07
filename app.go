package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"proxyinterceptor/internal/api"
	"proxyinterceptor/internal/ca"
	"proxyinterceptor/internal/capture"
	"proxyinterceptor/internal/config"
	"proxyinterceptor/internal/netinfo"
	"proxyinterceptor/internal/proxy"
	"proxyinterceptor/web"
)

type appOptions struct {
	headless    bool
	port        int
	uiAddr      string
	noBrowser   bool
	noAutostart bool
	configDir   string
	verbose     bool
}

// app holds everything shared by the desktop and headless front ends.
type app struct {
	opts  appOptions
	log   *slog.Logger
	store *capture.Store
	ca    *ca.CA
	proxy *proxy.Proxy
	api   *api.Server
	ui    *http.Server
	uiURL string
}

func newApp(opts appOptions) (*app, error) {
	level := slog.LevelWarn
	if opts.verbose {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	dir := opts.configDir
	if dir == "" {
		d, err := config.Dir()
		if err != nil {
			return nil, err
		}
		dir = d
	}
	cfg, err := config.Load(dir)
	if err != nil {
		log.Warn("could not read config, using defaults", "err", err)
	}
	if opts.port > 0 {
		cfg.Port = opts.port
	}
	authority, err := ca.LoadOrCreate(dir)
	if err != nil {
		return nil, fmt.Errorf("loading CA: %w", err)
	}
	store := capture.NewStore(capture.Limits{})
	p, err := proxy.New(store, authority, cfg.Proxy, log)
	if err != nil {
		return nil, err
	}
	p.LocalHandler = api.LocalHandler(authority)
	srv := api.New(&api.Server{
		Store:     store,
		Proxy:     p,
		CA:        authority,
		ConfigDir: dir,
		Version:   version,
		Static:    web.Static(),
		Log:       log,
	}, cfg)
	return &app{opts: opts, log: log, store: store, ca: authority, proxy: p, api: srv}, nil
}

// startUI serves the UI/API on loopback. If the preferred address is taken
// (e.g. a second instance), a random port is used instead.
func (a *app) startUI() error {
	addr := a.opts.uiAddr
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid --ui-addr %q: %w", addr, err)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("--ui-addr must be a loopback address (the UI has no authentication)")
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		ln, err = net.Listen("tcp", net.JoinHostPort(host, "0"))
		if err != nil {
			return err
		}
	}
	a.uiURL = "http://" + ln.Addr().String() + "/"
	a.api.UIURL = a.uiURL
	a.ui = &http.Server{Handler: a.api, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = a.ui.Serve(ln) }()
	return nil
}

func (a *app) autostart() {
	if a.opts.noAutostart {
		return
	}
	if err := a.api.StartProxy(0); err != nil {
		a.log.Warn("proxy did not start", "err", err)
	}
}

func (a *app) shutdown() {
	_ = a.proxy.Stop()
	if a.ui != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = a.ui.Shutdown(ctx)
	}
}

func runHeadless(a *app) error {
	if err := a.startUI(); err != nil {
		return err
	}
	a.autostart()
	fmt.Println("Proxy Interceptor", version)
	if addr, ok := a.proxy.Addr().(*net.TCPAddr); ok && a.proxy.Running() {
		fmt.Printf("Proxy listening on port %d. Point clients at one of:\n", addr.Port)
		for _, ad := range netinfo.Addresses() {
			mark := ""
			if ad.Recommended {
				mark = "  <- recommended"
			}
			fmt.Printf("  %s:%d  (%s)%s\n", ad.IP, addr.Port, ad.Interface, mark)
		}
	} else {
		fmt.Println("Proxy is NOT running — start it from the UI.")
	}
	fmt.Println("UI:", a.uiURL)
	if !a.opts.noBrowser {
		if err := openBrowser(a.uiURL); err != nil {
			a.log.Warn("could not open browser", "err", err)
		}
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	fmt.Println("\nShutting down…")
	a.shutdown()
	return nil
}

func openBrowser(url string) error {
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return errors.New("refusing to open non-http URL")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}
