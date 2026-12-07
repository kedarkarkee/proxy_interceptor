// Package netinfo lists the LAN addresses QA can point devices at.
package netinfo

import (
	"net"
	"net/netip"
	"sort"
	"strings"
)

// Address is one IPv4 address of this machine.
type Address struct {
	IP          string `json:"ip"`
	Interface   string `json:"interface"`
	Private     bool   `json:"private"`
	Virtual     bool   `json:"virtual"`     // VPN, VM, container bridge, ...
	Recommended bool   `json:"recommended"` // best guess for "the Wi-Fi/Ethernet address"
}

var virtualHints = []string{
	"utun", "tun", "tap", "bridge", "vmnet", "vboxnet", "docker", "veth", "virbr",
	"awdl", "llw", "anpi", "gif", "stf", "zt", "tailscale", "wg", "vethernet", "hyper-v",
	"virtualbox", "vmware", "wsl", "loopback", "npcap", "ppp", "ipsec",
}

func isVirtual(name string) bool {
	n := strings.ToLower(name)
	for _, h := range virtualHints {
		if strings.Contains(n, h) {
			return true
		}
	}
	return false
}

// Addresses returns usable IPv4 addresses, best candidates first. Exactly one
// address is marked Recommended when any exist.
func Addresses() []Address {
	var out []Address
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipn.IP)
			if !ok {
				continue
			}
			ip = ip.Unmap()
			if !ip.Is4() || ip.IsLinkLocalUnicast() || ip.IsLoopback() {
				continue
			}
			out = append(out, Address{
				IP:        ip.String(),
				Interface: ifc.Name,
				Private:   ip.IsPrivate(),
				Virtual:   isVirtual(ifc.Name),
			})
		}
	}
	score := func(a Address) int {
		s := 0
		if a.Private {
			s += 4
		}
		if !a.Virtual {
			s += 8
		}
		if strings.HasPrefix(a.IP, "192.168.") {
			s += 2 // home/office Wi-Fi is most often 192.168.x.x
		}
		n := strings.ToLower(a.Interface)
		if n == "en0" || strings.HasPrefix(n, "wi-fi") || strings.HasPrefix(n, "wlan") || strings.HasPrefix(n, "ethernet") || strings.HasPrefix(n, "eth") {
			s++
		}
		return s
	}
	sort.SliceStable(out, func(i, j int) bool { return score(out[i]) > score(out[j]) })
	if len(out) > 0 {
		out[0].Recommended = true
	}
	return out
}
