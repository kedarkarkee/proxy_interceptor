# internal/export

**Purpose:** turn captured entries into formats people use outside this app, and provide small parsing
helpers that the API reuses for the detail view.

**Used by:** `api`. **Uses:** `capture`, `decode`.

## Files

| File | What it does |
|---|---|
| `har.go` | `BuildHAR(entries, version)` produces a HAR 1.2 document that opens in Chrome DevTools, Charles, Proxyman and similar tools. Response bodies are decoded (gzip etc.), and binary bodies are base64-encoded. Timings are mapped to HAR rules (`connect` includes `ssl`; send/wait/receive never negative). Custom fields: `_resourceType`, `_error`, `_clientAddress`, `_device` (the X-QA-Device value) and `_webSocketMessages`. Helpers also used by the API: `NameValues` (sorted header list), `QueryParams` (decoded query string, original order), `RequestCookies`, `ResponseCookies` (parses `Set-Cookie` attributes). |
| `curl.go` | `Curl(entry)` builds a bash/zsh command that replays the request. It skips headers curl sets itself, adds `--compressed` when the app accepted compressed responses, and only uses `-X` when needed. Binary bodies are piped in with `printf -- '…' \| curl --data-binary @-`, because shell arguments can't contain NUL bytes and the `--` stops multipart bodies (which start with `--`) from being read as printf options. It warns if the body was truncated. |
| `export_test.go` | HAR round-trip (dates, decoded content, postData, query, cookies, timings). `TestCurlRoundTrip` **executes** the generated commands with real `curl` against a test server, for JSON, binary, GET and multipart-style bodies, and checks that the server receives identical requests. |
