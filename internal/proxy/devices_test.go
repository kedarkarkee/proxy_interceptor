package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDeviceTrackerIdentity(t *testing.T) {
	p := &Proxy{}
	p.devices.init()
	d := &p.devices
	// A tunnel before any header: registered under the IP.
	if got := d.identify("10.0.0.5:1111", "", ""); got.device != "" {
		t.Fatalf("no device expected yet, got %+v", got)
	}
	// First header request folds the IP-only record into the device.
	if got := d.identify("10.0.0.5:2222", "Pixel 7 · Android 15", "Dart/3.5"); got.device != "Pixel 7 · Android 15" || got.inferred {
		t.Fatalf("header not used: %+v", got)
	}
	// Request without the header from the same IP is attributed (inferred).
	if got := d.identify("10.0.0.5:3333", "", "okhttp"); got.device != "Pixel 7 · Android 15" || !got.inferred {
		t.Fatalf("expected inferred device: %+v", got)
	}
	// Same device after an IP change keeps its identity.
	d.identify("10.0.0.9:1", "Pixel 7 · Android 15", "")
	// Second device.
	d.identify("10.0.0.6:1", "iPhone 15 · iOS 18", "")
	// Unknown device without header.
	d.identify("10.0.0.7:1", "", "curl/8")

	cs := p.Clients()
	byID := map[string]ClientInfo{}
	for _, c := range cs {
		byID[c.ID] = c
	}
	if len(cs) != 3 {
		t.Fatalf("expected 3 clients, got %+v", cs)
	}
	px := byID["Pixel 7 · Android 15"]
	if px.Requests != 4 || px.IP != "10.0.0.9" || px.UserAgent != "Dart/3.5" {
		t.Fatalf("pixel record wrong: %+v", px)
	}
	if byID["ip:10.0.0.7"].Device != "" || byID["iPhone 15 · iOS 18"].Requests != 1 {
		t.Fatalf("other records wrong: %+v", byID)
	}
	p.ClearClients()
	if len(p.Clients()) != 0 {
		t.Fatal("clear failed")
	}
}

func TestDeviceHeaderCaptured(t *testing.T) {
	var gotHeader string
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api" {
			gotHeader = r.Header.Get("X-QA-Device")
		}
		io.WriteString(w, "ok")
	}))
	defer up.Close()
	h := newHarness(t, nil)
	c := h.client()

	req, _ := http.NewRequest("GET", up.URL+"/api", nil)
	req.Header.Set("X-QA-Device", "Pixel 7 · Android 15 · v2.3.1")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	// e.g. an image loader that does not send the header
	resp, err = c.Get(up.URL + "/img.png")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	all := h.waitDone(2)
	if gotHeader != "Pixel 7 · Android 15 · v2.3.1" {
		t.Fatalf("header must be forwarded unchanged, upstream saw %q", gotHeader)
	}
	if all[0].Device != "Pixel 7 · Android 15 · v2.3.1" || all[0].DeviceInferred {
		t.Fatalf("entry 1 device: %q inferred=%v", all[0].Device, all[0].DeviceInferred)
	}
	if all[1].Device != all[0].Device || !all[1].DeviceInferred {
		t.Fatalf("entry 2 should be inferred: %q inferred=%v", all[1].Device, all[1].DeviceInferred)
	}
	if s := all[1].Summarize(); s.Device != all[0].Device {
		t.Fatal("summary missing device")
	}
	if cs := h.p.Clients(); len(cs) != 1 || cs[0].Requests != 2 {
		t.Fatalf("expected a single device with 2 requests: %+v", cs)
	}
}

func TestPassthroughTunnelAttributedToDevice(t *testing.T) {
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer up.Close()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer plain.Close()
	h := newHarness(t, func(s *Settings) { s.PassthroughHosts = []string{"127.0.0.1"} })
	c := h.client()
	req, _ := http.NewRequest("GET", plain.URL, nil)
	req.Header.Set("X-QA-Device", "Tab S9")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	resp, err = c.Get(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	c.Transport.(*http.Transport).CloseIdleConnections()
	h.p.Stop()
	for _, e := range h.waitDone(2) {
		if e.Device != "Tab S9" {
			t.Fatalf("%s entry not attributed: %q", e.Kind, e.Device)
		}
	}
}
