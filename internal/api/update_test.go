package api

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/kedarkarkee/proxy_interceptor/internal/update"
)

type fakeUpdater struct {
	mu        sync.Mutex
	st        update.Status
	checked   int
	installed bool
	relaunch  bool
}

func (f *fakeUpdater) Status() update.Status { f.mu.Lock(); defer f.mu.Unlock(); return f.st }
func (f *fakeUpdater) Check(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checked++
	f.st.Latest, f.st.Available, f.st.CanInstall = "1.3.0", true, true
	return nil
}
func (f *fakeUpdater) Install(context.Context) (func() error, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installed = true
	f.st.State = update.StateRestarting
	return func() error { f.mu.Lock(); f.relaunch = true; f.mu.Unlock(); return nil }, nil
}

func TestUpdateEndpoints(t *testing.T) {
	f := newFixture(t)
	fu := &fakeUpdater{st: update.Status{Current: "1.2.0", Enabled: true, State: update.StateIdle}}
	quit := make(chan struct{})
	f.srv.Updater = fu
	f.srv.Quit = func() { close(quit) }

	// Status is embedded in /api/status for the UI.
	_, b := f.do("GET", "/api/status", nil)
	var st struct {
		Update *update.Status `json:"update"`
	}
	json.Unmarshal(b, &st)
	if st.Update == nil || st.Update.Current != "1.2.0" {
		t.Fatalf("status.update: %s", b)
	}
	// Install before anything is available is refused.
	if resp, _ := f.do("POST", "/api/update/install", nil); resp.StatusCode != http.StatusConflict {
		t.Fatalf("install without update: %d", resp.StatusCode)
	}
	_, b = f.do("POST", "/api/update/check", nil)
	var after update.Status
	json.Unmarshal(b, &after)
	if fu.checked != 1 || !after.Available || after.Latest != "1.3.0" {
		t.Fatalf("check: %s", b)
	}
	if resp, _ := f.do("POST", "/api/update/install", nil); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("install: %d", resp.StatusCode)
	}
	select {
	case <-quit:
	case <-time.After(3 * time.Second):
		t.Fatal("app did not quit after installing")
	}
	fu.mu.Lock()
	defer fu.mu.Unlock()
	if !fu.installed || !fu.relaunch {
		t.Fatalf("installed=%v relaunch=%v", fu.installed, fu.relaunch)
	}
}

func TestUpdateEndpointsWithoutUpdater(t *testing.T) {
	f := newFixture(t)
	if resp, _ := f.do("GET", "/api/update", nil); resp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("got %d", resp.StatusCode)
	}
	_, b := f.do("GET", "/api/status", nil)
	var st map[string]any
	json.Unmarshal(b, &st)
	if _, ok := st["update"]; ok {
		t.Fatal("update field should be omitted without an updater")
	}
}
