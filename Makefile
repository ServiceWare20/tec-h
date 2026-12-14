# build and stage write only under $(QA) and $(REMOTE):.cache/tec-h-qa, REMOTE being the remote
# machine's ssh host (no default: make stage REMOTE=<ssh host>). install and install-remote
# ship to the owner's machines: run them only at the owner-approved install step (plan S7).
QA     ?= $(or $(patsubst %/,%,$(TMPDIR)),/tmp)/tec-h-qa
PREFIX ?= $(HOME)/.local
REMOTE ?=
GO     := go
# pinned, run through go so nobody installs it; .goreleaser.yaml holds the release build.
# goreleaser v2.20.6 needs Go 1.27.4 or newer, above go.mod's: with the default GOTOOLCHAIN=auto, go
# downloads that toolchain on the first `make snapshot`; with GOTOOLCHAIN=local it stops instead.
GORELEASER := $(GO) run github.com/goreleaser/goreleaser/v2@v2.20.6
VERSION  ?= $(shell git describe --tags --always --dirty)
COMMIT   := $(shell git rev-parse --short HEAD)
BASE_URL ?=
export BASE_URL
# -trimpath keeps the build machine's paths out of the binary
SHIPFLAGS := -trimpath -ldflags "-s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT)"
DIST   := $(QA)/dist

CONFIG := $(or $(XDG_CONFIG_HOME),$(HOME)/.config)
# the old t3c folder is read until it has moved (as ship-scan.sh does)
PRIVATE_WORDS := $(or $(wildcard $(CONFIG)/tec-h/private-words),$(wildcard $(CONFIG)/t3c/private-words),$(CONFIG)/tec-h/private-words)

.PHONY: build build-darwin build-linux stage install install-remote test test-install scan-src dist stamp snapshot

# stop before building anything when a target that needs the remote machine has no REMOTE
ifneq ($(filter stage install-remote,$(MAKECMDGOALS)),)
$(if $(REMOTE),,$(error set REMOTE=<ssh host>))
endif

build: build-darwin build-linux

build-darwin:
	mkdir -p $(QA)
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 $(GO) build $(SHIPFLAGS) -o $(QA)/tec-h .

build-linux:
	mkdir -p $(QA)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build $(SHIPFLAGS) -o $(QA)/tec-h-linux .

# The tester folder: four archives, checksums.txt, get-tec-h.sh and README.md, then the ship scan.
# BASE_URL=<url> is stamped into get-tec-h.sh for `curl -fsSL <url>/get-tec-h.sh | sh`.
# ustar and COPYFILE_DISABLE keep macOS metadata out, so GNU tar unpacks the archives quietly;
# owner 0:0 with no names keeps the builder's user name out of the tar headers (GNU and bsdtar).
dist:
	rm -rf $(DIST)
	mkdir -p $(DIST)
	set -e; for p in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64; do \
		n=tec-h_$(VERSION)_$${p%/*}_$${p#*/}; \
		mkdir $(DIST)/$$n; \
		CGO_ENABLED=0 GOOS=$${p%/*} GOARCH=$${p#*/} $(GO) build $(SHIPFLAGS) -o $(DIST)/$$n/tec-h .; \
		mkdir $(DIST)/$$n/LICENSES; \
		cp scripts/install.sh README.md LICENSE NOTICE $(DIST)/$$n/; \
		cp LICENSES/Apache-2.0.txt $(DIST)/$$n/LICENSES/; \
		COPYFILE_DISABLE=1 tar --format ustar --owner=0 --group=0 --numeric-owner -czf $(DIST)/$$n.tar.gz -C $(DIST)/$$n tec-h install.sh README.md LICENSE NOTICE LICENSES/Apache-2.0.txt; \
		rm -r $(DIST)/$$n; \
	done
	cd $(DIST) && shasum -a 256 tec-h_*.tar.gz > checksums.txt
	$(MAKE) --no-print-directory stamp
	cp README.md $(DIST)/
	sh scripts/ship-scan.sh $(DIST)

# get-tec-h.sh into $(DIST) with BASE_URL stamped in single quotes, so & ; or a space stay in the
# URL; read from the environment, so the shell never parses it. Also run by get-tec-h_test.sh.
stamp:
	mkdir -p $(DIST)
	awk 'BEGIN { u = ENVIRON["BASE_URL"]; if (index(u, "\047")) { print "BASE_URL must not hold a quote" > "/dev/stderr"; exit 1 } } /^BASE_URL=$$/ { $$0 = "BASE_URL=\047" u "\047" } 1' scripts/get-tec-h.sh > $(DIST)/get-tec-h.sh

# The release build in ./dist, local only: nothing is tagged or published. Then the same checks a
# release gets: checksums verify, and the ship scan finds nothing in what a release uploads (the
# archives, checksums.txt, the cask and the stamped .stamp/get-tec-h.sh; goreleaser's own metadata
# holds its bot's address).
snapshot:
	rm -rf .stamp
	$(GORELEASER) check
	$(GORELEASER) release --snapshot --clean
	cd dist && shasum -a 256 -c checksums.txt
	@d=$$(mktemp -d) && trap 'rm -rf "$$d"' EXIT && cp dist/*.tar.gz dist/checksums.txt dist/homebrew/Casks/tec-h.rb .stamp/get-tec-h.sh "$$d" && sh scripts/ship-scan.sh "$$d"

stage: build
	ssh $(REMOTE) mkdir -p .cache/tec-h-qa
	scp $(QA)/tec-h-linux $(REMOTE):.cache/tec-h-qa/tec-h

# [owner: deploy] run only in plan step 7.2
install: build-darwin
	scripts/install.sh $(QA)/tec-h $(PREFIX)/bin

# [owner: deploy] run only in plan step 7.3; the rename avoids "text file busy" on a running tec-h
install-remote: build-linux
	scp $(QA)/tec-h-linux $(REMOTE):.local/bin/tec-h.new
	ssh $(REMOTE) 'chmod 755 .local/bin/tec-h.new && mv .local/bin/tec-h.new .local/bin/tec-h'

test:
	$(GO) test -race -count=1 ./...

test-install:
	sh scripts/install_test.sh
	sh scripts/get-tec-h_test.sh
	sh scripts/ship-scan_test.sh
	sh scripts/make-public_test.sh

# Scans exactly what would be published: every tracked file of HEAD, the scanner included.
scan-src:
	@test -f $(PRIVATE_WORDS) || { echo "missing $(PRIVATE_WORDS)" >&2; exit 1; }
	@d=$$(mktemp -d) && trap 'rm -rf "$$d"' EXIT && git archive HEAD | tar -x -C "$$d" && cd "$$d" && sh scripts/ship-scan.sh .
