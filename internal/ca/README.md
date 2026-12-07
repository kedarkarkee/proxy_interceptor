# internal/ca

**Purpose:** make HTTPS decryption possible. The proxy pretends to be every HTTPS server, so it needs a
certificate for each host. This package owns a local root certificate authority (CA) and signs per-host
("leaf") certificates on demand.

**Used by:** `proxy` (TLS server config), `api` (CA download, fingerprint), `app.go` (loads it at start-up).

## Files

| File | What it does |
|---|---|
| `ca.go` | `LoadOrCreate(dir)` loads `ca-cert.pem` / `ca-key.pem` from the config directory. It generates a new ECDSA P-256 root (valid 10 years) on first run, or if the files are corrupt or about to expire. `New()` creates a throwaway CA for tests. `LeafFor(host)` returns a certificate for a DNS name or IP, cached per host and valid 390 days (under Apple's 398-day limit). All leaves share one key, which makes minting fast. `ServerConfig(fallbackHost)` is the `tls.Config` the proxy uses: it picks the certificate by SNI and offers HTTP/1.1 only. Also `CertPEM`, `CertDER` (for device downloads) and `Fingerprint` (SHA-256, shown in the UI). |
| `ca_test.go` | Leaf certificates verify against the root for DNS names, IPs and host:port forms; host normalisation and caching; CA persistence across restarts. |

## Things to know
- The Flutter dev build accepts any certificate, so it never needs this CA installed. Installing it is only
  for browsers and apps that check certificates (the device page at `http://<proxy>/` offers `.crt` and `.pem`).
- The private key file is written with mode 0600. Anyone holding it could impersonate sites to devices that
  trust this CA, so never share the config directory.
- Deleting the two files makes the app generate a new CA, and devices that installed the old one must
  install the new one.
