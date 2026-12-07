---
name: run-and-verify
description: Launch Proxy Interceptor (headless or desktop), send real traffic through it, and verify captures via the API and the browser smoke test. Use after any change to the proxy, API or UI, or when asked to run/test the app.
---

# Run and verify Proxy Interceptor

Never use the user's real config or default ports for experiments.

## 1. Headless (fast loop)
```sh
cd <repo>
pkill -f /tmp/pi-headless; go build -o /tmp/pi-headless . || exit 1
D=$(mktemp -d)
/tmp/pi-headless --headless --no-browser --config-dir "$D" --port 18888 --ui-addr 127.0.0.1:18899 >/tmp/pi.log 2>&1 &
sleep 1; cat /tmp/pi.log            # prints proxy addresses and the UI URL
```

## 2. Send traffic
```sh
P=http://127.0.0.1:18888
curl -s -o /dev/null -w '%{http_code}\n' -x $P http://example.com/                       # plain HTTP
curl -s -o /dev/null -w '%{http_code}\n' -k -x $P -H 'X-QA-Device: Pixel 7 | Android 15' \
     'https://example.com/?q=1'                                                           # decrypted HTTPS + device
curl -s -o /dev/null -k -x $P -H 'Content-Type: application/json' -d '{"a":1}' https://httpbin.org/post
```
`-k` mimics the Flutter dev build (accepts any certificate).

## 3. Check what was captured
```sh
curl -s 'http://127.0.0.1:18899/api/entries?epoch=0&since=0' | python3 -c '
import json,sys
for e in json.load(sys.stdin)["entries"]:
    print(e["id"], e["method"], e["status"], e["state"], "dec" if e["intercepted"] else "   ", e.get("device",""), e["url"])'
curl -s http://127.0.0.1:18899/api/entries/2 | python3 -m json.tool | head -60      # full detail
curl -s http://127.0.0.1:18899/api/entries/2/body/res | head -c 300                  # decoded body
curl -s http://127.0.0.1:18899/api/status | python3 -m json.tool | head -40          # devices, settings
```

## 4. Browser smoke test (UI changes)
With the headless instance from step 1 running:
```sh
cd test/ui && npm install --silent && node smoke.mjs
```
Then **look at the screenshots** in `test/ui/screenshots/` with the Read tool. Passing checks don't prove the
layout looks right. If you add UI behaviour, add a check to `smoke.mjs`. Wait for DOM state rather than
sleeping, because rendering is requestAnimationFrame-debounced.

## 5. Real Dart/Dio client
`make e2e`: runs `test/dart_client/bin/e2e.dart` (same adapter config as the app) through a fresh proxy.

## 6. Desktop window
```sh
scripts/build.sh mac    # or: wails build -platform darwin/arm64 -skipbindings
"dist/Proxy Interceptor.app/Contents/MacOS/ProxyInterceptor" -v --config-dir "$(mktemp -d)" \
   --port 28888 --ui-addr 127.0.0.1:28899 >/tmp/pi-desktop.log 2>&1 &
sleep 5; grep 'ui request' /tmp/pi-desktop.log | awk '{print $6,$7}' | sort | uniq -c
```
Lines with `host=wails` mean the webview loaded the UI and is polling. Window screenshots need Screen
Recording permission, which is usually unavailable, so rely on these logs and on the loopback API at :28899.

## 7. Clean up
`pkill -f /tmp/pi-headless`; quit any desktop instance you started. If you sent traffic to the user's running
app (:8888/:8899), clear it: `curl -X POST :8899/api/clear` and `curl -X POST :8899/api/clients/clear`.
