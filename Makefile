# The commands AGENTS.md names.

GO ?= go

# The engine is a module at the version go.mod pins, never a workspace beside it,
# whoever names one. With both words on one line, make 3.81 takes the caller's.
override GOWORK := off
export GOWORK

# Recipes run without the options and functions of the shell make is called from:
# with one of those a failing script can count as a success.
SHELL := /usr/bin/env bash -p

# Today's engine, and the commit its linter is built from. The apps' DSL is
# checked against it until the new engine can load the apps. Moving the commit
# is a change of its own.
ENGINE_REPO   := https://github.com/znasllc-io/memql.git
ENGINE_COMMIT := 2bbe71105fcd472ffeffde741a2c1da4d0428eb7

# What moved here from the engine: lint.sh deletes these declarations and
# domains from its copy of the engine before it builds the linter. The linter's file name
# carries the list's hash, so a changed list builds it again.
MOVED  := scripts/moved.txt
LINTER := .cache/memqllint-$(ENGINE_COMMIT)-$(shell git hash-object $(MOVED) | cut -c1-12)

.PHONY: commerce-cli test test-client test-web test-looks test-live test-e7 test-i1 lint check-rules nodes deploy-cli owner-cli web-types interface-preview test-fleet fleet-measure fleet-client

## Run the native Go suite, after the linter.
test: lint test-client web-types
	MEMQL_LINTER=$(CURDIR)/$(LINTER) $(GO) test -count=1 ./...

## Run the tests of the Fleet machine program and of this repository's own rules. No model is called.
test-fleet:
	$(GO) test -count=1 $(FLEET_TEST_FLAGS) ./fleet/... ./cmd/memql-fleet/... ./cmd/os-fleet-measure/... ./interface/store ./tests/repo/...

fleet-client:
	$(GO) build -trimpath -o bin/memql-fleet ./cmd/memql-fleet

fleet-measure:
	@$(GO) run ./cmd/os-fleet-measure $(MEASURE_FLAGS)

## Run the generated Deployables client checks with the pinned test tools.
test-client:
	@GO="$(GO)" bash scripts/build-tool.sh client "$(ENGINE_REPO)" "$(ENGINE_COMMIT)" "$(MOVED)" .cache deployables pipelines branding

## Run the WebAssembly lifecycle tests, the interface app's browser tests and the sandbox's ticket page in headless Chromium.
test-web: web-types
	BROWSER="$(BROWSER)" $(GO) test -count=1 -timeout 30m -v ./interface/web/testdata/browser ./interface/web/app/testdata/browser ./deployables/sites/testdata/browser

## Draw every screen in every look, brand kit, room, mode and width in headless Chromium and measure text contrast, fit, control shapes, glare, the brand's mark and the focus ring.
## LOOKS and KITS name the looks and kits to measure, comma-separated; all by default.
test-looks:
	TEST_LOOKS=1 LOOKS="$(LOOKS)" KITS="$(KITS)" BROWSER="$(BROWSER)" $(GO) test -count=1 -timeout 120m -v -run '^TestLooks$$' ./interface/web/app/testdata/browser

# The TypeScript compiler, installed under .cache/ at the version the lock file pins.
WEB_APP   := interface/web/app
WEB_TOOLS := .cache/web-tools-$(shell git hash-object $(WEB_APP)/package-lock.json | cut -c1-12)

## Check the interface app's TypeScript with the pinned compiler.
web-types: $(WEB_TOOLS)/.installed
	$(WEB_TOOLS)/node_modules/.bin/tsc --noEmit -p $(WEB_APP)

$(WEB_TOOLS)/.installed: $(WEB_APP)/package.json $(WEB_APP)/package-lock.json
	@mkdir -p $(WEB_TOOLS) && cp $(WEB_APP)/package.json $(WEB_APP)/package-lock.json $(WEB_TOOLS)/
	cd $(WEB_TOOLS) && npm ci --ignore-scripts
	@touch $@

## Open the gallery on this machine: the catalogue's screens and the example screens in every look, colour scheme, room, light and dark, at a phone's and a desk's width, and a live page against a stand-in for the sign-in node.
interface-preview:
	$(GO) run ./cmd/os-interface-preview $(PREVIEW_FLAGS)

## Check this repository's rules with the pinned Engine's script: every test in tests/repo and in a file
## named *_gate_test.go, *_gates_test.go or the same without a beginning. No node program is built before they have passed.
# bash -p takes no options, functions or start-up file from the calling shell.
check-rules:
	@GO="$(GO)" bash -p scripts/check-rules.sh

## Check the rules, then build the sign-in, API and general-purpose OS node programs into bin/.
# One command: make can be told to ignore a failure or to take a target as made.
# The builds have the flags of go that the checks have. Of the caller's that is how
# much runs at once: another can put into a program what nobody checked.
nodes:
	GO="$(GO)" bash -p scripts/check-rules.sh && \
	GOFLAGS="$$(GO="$(GO)" bash -p scripts/go-flags.sh)" && export GOFLAGS && \
	$(GO) build -tags identity -o bin/os-identity ./node && \
	$(GO) build -tags bff -o bin/os-bff ./node && \
	$(GO) build -o bin/os-node ./node

## Run the live SDK, build worker and public site cases on a fresh database.
test-live: nodes deploy-cli
	@GO="$(GO)" bash scripts/live.sh

## Lint the apps' DSL with today's linter, at ENGINE_COMMIT.
lint: $(LINTER)
	@bash scripts/lint.sh run $(LINTER) . $(MOVED)

$(LINTER): scripts/build-tool.sh scripts/lint.sh
	@GO=$(GO) bash scripts/lint.sh build $(ENGINE_REPO) $(ENGINE_COMMIT) $(MOVED) $@


## Build the headless operator program.
deploy-cli:
	$(GO) build -o bin/os-deploy ./cmd/os-deploy

## Build the owner's program, and beside it the os-deploy it runs.
owner-cli: deploy-cli
	$(GO) build -o bin/memql-owner ./cmd/memql-owner

## Verify the operator program on the disposable E7 installation.
test-e7: deploy-cli
	@GO="$(GO)" bash scripts/test-e7.sh

## Verify two isolated instances on one local cluster and shared PostgreSQL server.
test-i1: deploy-cli
	$(GO) test -count=1 ./scripts/testdata/e7-source
	@GO="$(GO)" bash scripts/test-i1.sh

.PHONY: images publish-images test-release-images

## Build four OS-linked node images using the pinned Engine recipe.
images:
	@GO="$(GO)" bash scripts/os-images.sh build

## Publish those images to IMAGE_REGISTRY and record their digests in IMAGE_PINS.
publish-images:
	@GO="$(GO)" bash scripts/os-images.sh publish

## Exercise the published workbench toolchain and run a fresh installation by digest.
test-release-images:
	@GO="$(GO)" bash scripts/test-e7.sh --release-images

.PHONY: pipeline-cli test-p3

## The separate, headless pipeline operator. No node starts it automatically.
pipeline-cli:
	$(GO) build -o bin/os-pipeline ./cmd/os-pipeline

## Verify isolated Jobs and persisted outcomes on a fresh local cluster.
test-p3: pipeline-cli
	@GO="$(GO)" bash scripts/test-p3.sh

commerce-cli:
	$(GO) build -o bin/os-commerce ./cmd/os-commerce
