BINARY := gentle-mobile-hub
DIST_DIR := dist
VERSION ?= dev
LDFLAGS := -s -w -X main.version=$(VERSION)

RELEASE_DIR := $(DIST_DIR)/release
RELEASE_TARGETS := darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64

.PHONY: build test race vet cross-build release-assets test-scripts test-js clean

build:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST_DIR)/$(BINARY) ./cmd/gentle-mobile-hub

test:
	go test ./...

race:
	go test -race -v ./...

vet:
	go vet ./...

cross-build:
	@mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST_DIR)/$(BINARY)-linux-amd64 ./cmd/gentle-mobile-hub
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST_DIR)/$(BINARY)-windows-amd64.exe ./cmd/gentle-mobile-hub
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST_DIR)/$(BINARY)-darwin-arm64 ./cmd/gentle-mobile-hub

# Build every release asset into dist/release: binaries, SHA256SUMS, installers, Homebrew formula.
# VERSION is read from the environment inside recipes (never expanded by make into shell text)
# and must be strict semver, because it ends up in Ruby strings in the formula.
release-assets: export RELEASE_VERSION = $(VERSION)
release-assets:
	@printf '%s' "$$RELEASE_VERSION" | grep -Eq '^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$$' || { echo "release-assets: set VERSION to X.Y.Z or vX.Y.Z, for example make release-assets VERSION=v0.2.0" >&2; exit 1; }
	rm -rf $(RELEASE_DIR)
	@mkdir -p $(RELEASE_DIR)
	@for t in $(RELEASE_TARGETS); do \
		os=$${t%/*}; arch=$${t#*/}; ext=; [ "$$os" = windows ] && ext=.exe; \
		echo "build $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "-s -w -X main.version=$$RELEASE_VERSION" -o $(RELEASE_DIR)/$(BINARY)-$$os-$$arch$$ext ./cmd/gentle-mobile-hub || exit 1; \
	done
	cp scripts/install.sh scripts/install.ps1 $(RELEASE_DIR)/
	cd $(RELEASE_DIR) && files=$$(LC_ALL=C ls | grep -v '^SHA256SUMS$$') && \
		if command -v sha256sum >/dev/null 2>&1; then sha256sum $$files; else shasum -a 256 $$files; fi > SHA256SUMS
	sh scripts/homebrew-formula.sh "$$RELEASE_VERSION" $(RELEASE_DIR)/SHA256SUMS > $(RELEASE_DIR)/$(BINARY).rb
	@echo "release assets in $(RELEASE_DIR)"

test-scripts:
	sh scripts/test/test-install.sh
	sh scripts/test/test-formula.sh
	bash scripts/test/test-provision.sh

test-js:
	npm test

clean:
	rm -rf $(DIST_DIR)
