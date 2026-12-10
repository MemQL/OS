# The commands AGENTS.md names.

GO ?= go

.PHONY: test

## Run every test.
test:
	$(GO) test -count=1 ./...
