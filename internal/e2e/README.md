# internal/e2e

**Purpose:** prove the proxy works with the **real client stack** the Flutter app uses (Dart's `HttpClient`
through Dio's `IOHttpClientAdapter`), not just with Go test clients.

It is excluded from normal builds and `go test ./...` by the `e2e` build tag, because it needs the Dart SDK.

## Files

| File | What it does |
|---|---|
| `dart_test.go` | `TestDartDioClient` starts a self-signed HTTPS test server and a plain HTTP test server (`upstreamMux`: users, login, upload, gzip, plain PUT, WebSocket echo) and a fresh proxy. It then runs `dart run bin/e2e.dart` in `test/dart_client` with `QA_PROXY` / `UPSTREAM` / `UPSTREAM_HTTP` set, checks the Dart program's results, and asserts what the proxy captured: decryption, query/headers, JSON and multipart bodies, gzip, the 404, plain HTTP, WebSocket frames in both directions, and that every request is attributed to the `X-QA-Device` value (the WebSocket by IP inference, because `dart:io` WebSockets don't go through Dio). |

The Dart side is `test/dart_client/bin/e2e.dart`, which uses the same adapter configuration as the app.

## Run
```sh
cd test/dart_client && dart pub get     # once
cd ../.. && make e2e                    # = go test -tags e2e -count=1 -v ./internal/e2e/
```
It skips itself if `dart` isn't on the PATH.
