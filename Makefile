# The commands AGENTS.md names.

GO ?= go

# Today's engine, and the commit its linter is built from. The apps' DSL is
# checked against it until the new engine can load the apps. Moving the commit
# is a change of its own.
ENGINE_REPO   := https://github.com/znasllc-io/memql.git
ENGINE_COMMIT := 2bbe71105fcd472ffeffde741a2c1da4d0428eb7
LINTER        := .cache/memqllint-$(ENGINE_COMMIT)

.PHONY: test test-web lint

## Run the native Go suite, after the linter.
test: lint
	MEMQL_LINTER=$(CURDIR)/$(LINTER) $(GO) test -count=1 ./...

## Run the WebAssembly lifecycle tests in headless Chromium.
test-web:
	BROWSER="$(BROWSER)" $(GO) test -count=1 -v ./interface/web/testdata/browser

## Lint the apps' DSL with today's linter, at ENGINE_COMMIT.
lint: $(LINTER)
	@bash scripts/lint.sh run $(LINTER) .

$(LINTER):
	@GO=$(GO) bash scripts/lint.sh build $(ENGINE_REPO) $(ENGINE_COMMIT) $@
