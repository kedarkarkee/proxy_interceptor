# internal/netinfo

**Purpose:** answer "which address should QA type into the phone?". A laptop often has several IPs (Wi-Fi,
Ethernet, VPN, Docker, VM bridges). This package lists them and recommends the most likely Wi-Fi/Ethernet one.

**Used by:** `api` (Setup screen's address dropdown, `/api/status`), `app.go` (headless start-up banner).

## Files

| File | What it does |
|---|---|
| `netinfo.go` | `Addresses()` returns IPv4 addresses on interfaces that are up. It skips loopback and link-local (169.254.x.x) addresses, flags private-range and virtual interfaces (utun, docker, vmnet, vEthernet, tailscale, WSL… see `virtualHints`), sorts best-first and marks exactly one as `Recommended`. The ranking prefers physical over virtual, private over public, 192.168.x.x, and names like `en0` / `Wi-Fi` / `eth`. |

## Things to know
- The proxy always listens on **all** interfaces. The chosen address only affects what is displayed and
  encoded in the QR code.
- IPv6 is deliberately left out: QA type these addresses by hand, and Dart's `PROXY host:port` would need
  brackets.
- No tests: the output depends on the machine. Check by running the app, since the start-up banner and the
  Setup screen list the detected addresses.
