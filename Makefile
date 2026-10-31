BIN     ?= $(HOME)/.local/bin/mock
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
# Ad-hoc signature with the hardened runtime: macOS then refuses to load other
# code into mock (DYLD_INSERT_LIBRARIES) or let other programs debug it, which
# matters because only mock may use its CA key in the Keychain.
SIGN    := codesign --force --sign - --options runtime
OWNER   ?= Antimatterr
TAP_DIR ?= ../homebrew-tap

.PHONY: build install test test-go test-web web web-dev restart release formula

# The dashboard (web/: SolidJS + TypeScript + Vite) is built into web/dist,
# which the Go binary embeds. It is rebuilt only when its sources change.
WEB_SRC := $(shell find web/src -type f) web/index.html web/vite.config.ts web/tsconfig.json

web: web/dist/index.html

web/node_modules/.package-lock.json: web/package.json web/package-lock.json
	cd web && npm ci

web/dist/index.html: web/node_modules/.package-lock.json $(WEB_SRC)
	cd web && npm run build

# Dashboard with hot reload on http://127.0.0.1:5173, using the API of the
# running `mock serve`. Sign it in with `mock open --dev`.
web-dev: web/node_modules/.package-lock.json
	cd web && npm run dev

build: web
	go build -ldflags "$(LDFLAGS)" -o bin/mock ./cmd/mock
	$(SIGN) bin/mock

# Installs `mock` on PATH, plus `gomock` (the same binary), which prints every
# command with its description. Data lives in ~/.mockctl.
# The new binary is renamed into place: go build won't overwrite a binary it
# didn't build (like the universal one from a release), and a running mock
# keeps its old file.
install: web
	go build -ldflags "$(LDFLAGS)" -o $(BIN).new ./cmd/mock
	$(SIGN) $(BIN).new
	mv -f $(BIN).new $(BIN)
	ln -sf $(notdir $(BIN)) $(dir $(BIN))gomock

test: test-go test-web

test-go:
	go vet ./...
	go test -race ./...

test-web: web/node_modules/.package-lock.json
	cd web && npm run typecheck && npm test

# Rebuild and restart the LaunchAgent-managed `mock serve`.
restart: install
	$(BIN) restart

# Builds the release archive into dist/: one universal binary (Apple silicon
# + Intel), so the formula needs a single download.
#   make release TAG=v0.1.0
release:
	@test -n "$(TAG)" || (echo "usage: make release TAG=v0.1.0" && exit 1)
	$(MAKE) web
	rm -rf dist && mkdir -p dist/universal
	for arch in arm64 amd64; do \
		CGO_ENABLED=0 GOOS=darwin GOARCH=$$arch go build -trimpath -ldflags "-s -w -X main.version=$(TAG)" -o dist/mock-$$arch ./cmd/mock || exit 1; \
	done
	lipo -create -output dist/universal/mock dist/mock-arm64 dist/mock-amd64
	$(SIGN) dist/universal/mock
	tar -C dist/universal -czf dist/mockctl-$(TAG)-darwin-universal.tar.gz mock
	cd dist && shasum -a 256 mockctl-$(TAG)-darwin-universal.tar.gz > checksums.txt && cat checksums.txt

# Writes Formula/mockctl.rb for the archive in dist/ into the tap checkout.
#   make formula TAG=v0.1.0 [OWNER=<github user>] [TAP_DIR=../homebrew-tap]
formula:
	@test -n "$(TAG)" || (echo "usage: make formula TAG=v0.1.0" && exit 1)
	scripts/formula.sh $(OWNER) $(TAG) $(TAP_DIR)
