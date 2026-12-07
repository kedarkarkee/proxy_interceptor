package proxy

import (
	"sort"
	"strings"
	"sync"
	"time"
)

// DefaultDeviceHeader is the header the app's dev flavor sends to identify
// the physical test device, e.g. "Pixel 7 · Android 15 · v2.3.1 (412)".
const DefaultDeviceHeader = "X-QA-Device"

const maxDeviceLen = 200

// ClientInfo describes a device that has used the proxy. Devices that send
// the device header are keyed by its value, so they keep their identity when
// their IP changes; others are keyed by IP ("ip:192.168.1.40").
type ClientInfo struct {
	ID        string    `json:"id"`
	Device    string    `json:"device,omitempty"` // header value, "" if never sent
	IP        string    `json:"ip"`               // most recent IP
	FirstSeen time.Time `json:"firstSeen"`
	LastSeen  time.Time `json:"lastSeen"`
	Requests  int64     `json:"requests"`
	UserAgent string    `json:"userAgent"`
}

type deviceTracker struct {
	mu       sync.Mutex
	clients  map[string]*ClientInfo
	ipDevice map[string]string // IP -> last device header seen from it
}

func (t *deviceTracker) init() {
	t.clients = map[string]*ClientInfo{}
	t.ipDevice = map[string]string{}
}

type deviceID struct {
	device   string
	inferred bool
}

// identify records a request from remoteAddr and returns the device it
// belongs to. header is the device header value ("" when absent).
func (t *deviceTracker) identify(remoteAddr, header, ua string) deviceID {
	ip := hostOnly(remoteAddr)
	header = strings.TrimSpace(header)
	if len(header) > maxDeviceLen {
		header = header[:maxDeviceLen]
	}
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()

	var out deviceID
	id := "ip:" + ip
	switch {
	case header != "":
		out.device = header
		id = header
		t.ipDevice[ip] = header
		// Requests seen from this IP before the first header (e.g. a tunnel)
		// were registered under the IP; fold them into the device.
		if anon, ok := t.clients["ip:"+ip]; ok {
			delete(t.clients, "ip:"+ip)
			if dev, ok := t.clients[id]; ok {
				dev.Requests += anon.Requests
			} else {
				anon.ID, anon.Device = id, header
				t.clients[id] = anon
			}
		}
	default:
		if d, ok := t.ipDevice[ip]; ok {
			out.device, out.inferred = d, true
			id = d
		}
	}
	c, ok := t.clients[id]
	if !ok {
		c = &ClientInfo{ID: id, Device: out.device, FirstSeen: now}
		t.clients[id] = c
	}
	c.IP = ip
	c.LastSeen = now
	c.Requests++
	if ua != "" && (header != "" || c.UserAgent == "") {
		c.UserAgent = ua
	}
	return out
}

// Clients returns the devices that have used the proxy, most recent first.
func (p *Proxy) Clients() []ClientInfo {
	t := &p.devices
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]ClientInfo, 0, len(t.clients))
	for _, c := range t.clients {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })
	return out
}

// ClearClients forgets the device list and IP associations.
func (p *Proxy) ClearClients() {
	t := &p.devices
	t.mu.Lock()
	t.init()
	t.mu.Unlock()
}
