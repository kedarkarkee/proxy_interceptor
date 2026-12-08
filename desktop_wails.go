//go:build desktop

package main

import (
	"context"
	"errors"
	"os"
	"sync/atomic"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

const desktopAvailable = true

// desktop implements api.Desktop with native dialogs via the Wails runtime.
type desktop struct {
	ctx atomic.Pointer[context.Context]
}

var errNotReady = errors.New("window not ready yet")

func (d *desktop) context() (context.Context, error) {
	if c := d.ctx.Load(); c != nil {
		return *c, nil
	}
	return nil, errNotReady
}

func (d *desktop) SaveFile(title, name string, data []byte) (string, error) {
	ctx, err := d.context()
	if err != nil {
		return "", err
	}
	path, err := wruntime.SaveFileDialog(ctx, wruntime.SaveDialogOptions{Title: title, DefaultFilename: name})
	if err != nil || path == "" {
		return "", err
	}
	return path, os.WriteFile(path, data, 0o644)
}

func (d *desktop) SetClipboard(text string) error {
	ctx, err := d.context()
	if err != nil {
		return err
	}
	return wruntime.ClipboardSetText(ctx, text)
}

func (d *desktop) OpenURL(url string) error {
	ctx, err := d.context()
	if err != nil {
		return err
	}
	wruntime.BrowserOpenURL(ctx, url)
	return nil
}

func runDesktop(a *app) error {
	// The loopback UI server also runs in desktop mode: it lets QA open the
	// UI in a browser too, and lets scripts/tests drive the API.
	if err := a.startUI(); err != nil {
		a.log.Warn("UI server not started", "err", err)
	}
	d := &desktop{}
	a.api.Desktop = d
	return wails.Run(&options.App{
		Title:     "Proxy Interceptor",
		Width:     1400,
		Height:    900,
		MinWidth:  900,
		MinHeight: 600,
		AssetServer: &assetserver.Options{
			Handler: a.api, // every request (UI files + /api) goes to the Go handler
		},
		OnStartup: func(ctx context.Context) {
			d.ctx.Store(&ctx)
			a.api.Quit = func() { wruntime.Quit(ctx) }
			// Async: right after an update the old instance may still hold the port.
			go a.autostart()
			go a.updater.Run(ctx)
		},
		OnShutdown: func(context.Context) { a.shutdown() },
		Mac: &mac.Options{
			About: &mac.AboutInfo{Title: "Proxy Interceptor", Message: "HTTP(S) debugging proxy for QA\nVersion " + version},
		},
		Windows: &windows.Options{},
	})
}
