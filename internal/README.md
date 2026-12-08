# internal/

All application code except the entry point (`main.go`, `app.go`, `desktop_*.go` in the repo root) and the
frontend (`web/`). Go's `internal/` rule means these packages can only be imported by this module.

How the packages depend on each other (arrows mean "imports"):

```
              main / app.go
           /   |    |    \     \
        api  proxy  config  netinfo  update
       / | \   |  \    |              ▲
 export  |  decode ca  proxy           │
     \   |   /     |                   │
      capture ◀────┘     api ──────────┘ (status type)
```

| Package | One-line purpose |
|---|---|
| [`proxy/`](proxy/README.md) | The intercepting proxy itself: forwards traffic, decrypts HTTPS, records everything |
| [`capture/`](capture/README.md) | Data model for a captured request (`Entry`) and the in-memory `Store` the UI polls |
| [`ca/`](ca/README.md) | Local certificate authority: root cert + per-host certificates for HTTPS interception |
| [`api/`](api/README.md) | HTTP API the UI talks to, plus the small page devices see on the proxy port |
| [`export/`](export/README.md) | Converts entries to HAR and cURL; header/cookie/query helpers |
| [`decode/`](decode/README.md) | Undoes gzip/deflate/brotli/zstd so bodies can be displayed |
| [`netinfo/`](netinfo/README.md) | Finds this machine's LAN IPs and picks the one to show QA |
| [`config/`](config/README.md) | Loads/saves `config.json` (port, settings, device names) |
| [`update/`](update/README.md) | Self-update from GitHub Releases: signed manifest, download, swap, relaunch |
| [`e2e/`](e2e/README.md) | End-to-end test that runs a real Dart/Dio client through the proxy |

Start with `proxy/` and `capture/`; everything else serves them. The big picture is in
[`docs/ARCHITECTURE.md`](../docs/ARCHITECTURE.md).
