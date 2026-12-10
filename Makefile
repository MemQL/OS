# The commands AGENTS.md names.

GO ?= go

.PHONY: test test-web

## Run the native Go suite.
test:
	$(GO) test -count=1 ./...

## Run the WebAssembly lifecycle tests in headless Chromium.
test-web:
	BROWSER="$(BROWSER)" $(GO) test -count=1 -v ./interface/web/testdata/browser
