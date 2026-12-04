# Technitium DNS Sync — nginx-ui plugin build.
# The nginx-ui CLI is the brew-installed binary; override with NGINX_UI=...

NGINX_UI   ?= nginx-ui
KEY        ?=

ID        := $(shell python3 -c 'import json;print(json.load(open("plugin.json"))["id"])')
VERSION   := $(shell python3 -c 'import json;print(json.load(open("plugin.json"))["version"])')
PKG       := out/$(ID)-$(VERSION).tar.gz
STAGE     := build/stage
PLATFORMS := linux/amd64 linux/arm64 darwin/arm64
GOFLAGS_BUILD := -trimpath -ldflags "-s -w"
# The CLI opens a database next to its config; keep build-time calls in build/.
CLI_CONFIG := build/cli/app.ini
CLI        := $(NGINX_UI) --config $(CLI_CONFIG)

.PHONY: all test test-go test-web web build stage lint conformance pack inspect dev-up dev-down e2e screenshots hooks changelog release clean

all: build web

## test: Go unit tests (race) and webapp type check
test: test-go test-web

test-go:
	go vet ./...
	go test -race ./...

test-web: webapp/node_modules
	npm --prefix webapp run typecheck

webapp/node_modules: webapp/package.json
	npm --prefix webapp install --no-audit --no-fund
	@touch $@

## web: build the browser bundle and merge its shared ranges into plugin.json
web: webapp/node_modules
	npm --prefix webapp run build

## build: cross-compile the plugin binary for every platform in plugin.json
build:
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		echo "go build $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build $(GOFLAGS_BUILD) -o dist/$$os-$$arch/technitium-sync ./cmd/technitium-sync || exit 1; \
	done

## stage: assemble the package directory
stage: build web
	rm -rf $(STAGE)
	mkdir -p $(STAGE)/dist $(STAGE)/webapp/dist
	cp plugin.json README.md LICENSE $(STAGE)/
	@for p in $(PLATFORMS); do d=$$(echo $$p | tr / -); cp -R dist/$$d $(STAGE)/dist/; done
	cp webapp/dist/main.js webapp/dist/style.css webapp/dist/icon.svg $(STAGE)/webapp/dist/
	@[ ! -f plugin.signer ] || cp plugin.signer plugin.signer.minisig $(STAGE)/

## lint: nginx-ui plugin lint on the staged package
lint: stage
	@mkdir -p $(dir $(CLI_CONFIG)) && touch $(CLI_CONFIG)
	$(NGINX_UI) plugin lint --config $(CLI_CONFIG) $(STAGE)

## conformance: run the nginx-ui conformance cases against this platform's binary
conformance: stage
	@mkdir -p $(dir $(CLI_CONFIG)) && touch $(CLI_CONFIG)
	$(NGINX_UI) plugin conformance --config $(CLI_CONFIG) --timeout 90s $(STAGE)

## pack: lint and pack (signed when KEY=path/to/signing.key is given)
pack: lint
	@mkdir -p out
	$(NGINX_UI) plugin pack --config $(CLI_CONFIG) $(if $(KEY),--key $(KEY)) $(STAGE) $(PKG)
	$(NGINX_UI) plugin inspect --config $(CLI_CONFIG) $(PKG) 2>/dev/null

inspect:
	@mkdir -p $(dir $(CLI_CONFIG)) && touch $(CLI_CONFIG)
	$(NGINX_UI) plugin inspect --config $(CLI_CONFIG) $(PKG) 2>/dev/null

## e2e: end-to-end test in Docker (Technitium + nginx-ui with nginx), torn down afterwards
e2e: pack
	./e2e/run.sh

## dev-up: the same Docker stack with the plugin installed and configured, left running
dev-up: pack
	./e2e/run.sh --up

## screenshots: marketplace screenshots into docs/screenshots, from demo data in the Docker stack.
## Pass KEY=path/to/signing.key: unsigned packages show an "Unsigned" badge in the screenshots.
screenshots: pack
	@[ -n "$(KEY)" ] || echo "warning: no KEY given, the plugin shows as unsigned in the screenshots"
	./e2e/run.sh --screenshots

## dev-down: remove the Docker stack and its volumes
dev-down:
	./e2e/run.sh --down

## hooks: install the cocogitto commit-msg hook (conventional commits)
hooks:
	cog install-hook --all --overwrite

## changelog: preview the changelog cocogitto would write
changelog:
	cog changelog

## release: bump version (BUMP=--patch|--minor|--major, default --auto), update CHANGELOG.md, commit and tag
release:
	cog bump $(or $(BUMP),--auto)

clean:
	rm -rf build out dist webapp/dist database.db plugins
