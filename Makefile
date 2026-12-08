.PHONY: test e2e ui-smoke run run-desktop dist mac windows cli release release-dry icon clean

test:            ## unit + integration tests
	go test -race ./...

e2e:             ## real Dart/Dio client through the proxy (needs dart)
	cd test/dart_client && dart pub get >/dev/null
	go test -tags e2e -count=1 -v ./internal/e2e/

ui-smoke:        ## browser test; app must be running: make run ARGS="--port 18888 --ui-addr 127.0.0.1:18899 --no-browser"
	cd test/ui && npm install --silent && node smoke.mjs

run:             ## headless: UI in your browser
	go run . --headless $(ARGS)

run-desktop:     ## native window (dev build)
	wails build -platform darwin/arm64 -skipbindings && open "build/bin/Proxy Interceptor.app"

dist:            ## all release artifacts into dist/
	scripts/build.sh all

mac:     ; scripts/build.sh mac
windows: ; scripts/build.sh windows
cli:     ; scripts/build.sh cli

release:         ## publish to GitHub Releases: make release VERSION=1.3.0 (see docs/BUILDING.md)
	VERSION=$(VERSION) scripts/release.sh

release-dry:     ## build + sign a release without uploading
	VERSION=$(VERSION) DRY_RUN=1 scripts/release.sh

icon:            ## regenerate build/appicon.png
	go run ./scripts/genicon

clean:
	rm -rf dist build/bin web/wailsjs
