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
release-assets:
	@case "$(VERSION)" in dev|"") echo "release-assets: set VERSION, for example make release-assets VERSION=v0.2.0" >&2; exit 1;; esac
	rm -rf $(RELEASE_DIR)
	@mkdir -p $(RELEASE_DIR)
	@for t in $(RELEASE_TARGETS); do \
		os=$${t%/*}; arch=$${t#*/}; ext=; [ "$$os" = windows ] && ext=.exe; \
		echo "build $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS)" -o $(RELEASE_DIR)/$(BINARY)-$$os-$$arch$$ext ./cmd/gentle-mobile-hub || exit 1; \
	done
	cp scripts/install.sh scripts/install.ps1 $(RELEASE_DIR)/
	cd $(RELEASE_DIR) && LC_ALL=C sha256sum $$(LC_ALL=C ls | grep -v '^SHA256SUMS$$') > SHA256SUMS
	sh scripts/homebrew-formula.sh $(VERSION) $(RELEASE_DIR)/SHA256SUMS > $(RELEASE_DIR)/$(BINARY).rb
	@echo "release assets in $(RELEASE_DIR)"

test-scripts:
	sh scripts/test/test-install.sh
	sh scripts/test/test-formula.sh

test-js:
	npm test

clean:
	rm -rf $(DIST_DIR)
