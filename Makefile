# Release builds are tagged vX.Y.Z; match only those so older tags (EasyIMS has
# baseline-2026-12-13) never name a build. With no v-tag it falls back to the commit.
VERSION ?= $(shell git describe --tags --match 'v*' --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS := -s -w -X github.com/paulmataruso/easyims/internal/version.Version=$(VERSION) -X github.com/paulmataruso/easyims/internal/version.Commit=$(COMMIT)
GOFLAGS := -trimpath
BINS    := easyims-api easyims-agent easyimsctl easyims-chfgw easyims-mm1

# The MMTel server is built from the module EasyCore-MMTel at the pinned tag (ADR-0047), on the node by
# packaging/mmtel/install-mmtel.sh. A release also bundles the same tag, built from the module cache, as the build
# the installer falls back to when the repository or go.dev cannot be reached.
MMTEL_TAG := $(shell sed -n 's/^SOURCE_TAG=//p' packaging/mmtel/source.env)
MMTEL_REF := $(shell sed -n 's/^SOURCE_REF=//p' packaging/mmtel/source.env)
MMTEL_LDFLAGS := -s -w -X main.version=$(MMTEL_TAG) -X main.commit=$(MMTEL_REF)

# Release trust (make dist). RELEASE_SIGNING_KEY_FILE (a file) or RELEASE_SIGNING_KEY
# (the key's text, for CI) signs release.json into release.sig; neither is ever
# committed. Without one the release is unsigned: a node takes it only on the
# owner's pinned sha256. OFFLINE=1 adds the prebuilt Kamailio modules and the
# pyHSS bundle (KAMAILIO_PREBUILT, PYHSS_OFFLINE), so installing the release
# needs no internet.
OFFLINE ?= 0
KAMAILIO_PREBUILT ?= dist/kamailio-prebuilt
PYHSS_OFFLINE ?= dist/pyhss-offline
MIN_UPGRADE_FROM ?=

.PHONY: all build web go mmtel-bundled smsc smsc-test mmsc mmsc-test vet lint clean dist release-keygen kamailio-prebuilt pyhss-offline openapi

all: build

build: web go smsc mmsc

go:
	@mkdir -p bin
	@for b in $(BINS); do CGO_ENABLED=0 go build $(GOFLAGS) -ldflags '$(LDFLAGS)' -o bin/$$b ./cmd/$$b || exit 1; done

web:
	@if [ -f web/package.json ]; then cd web && npm ci && npm run build; fi

# bin/easyims-mmtel: the module at the pinned tag, with the ldflags install-mmtel.sh uses. The tag is the go.mod
# version (a test keeps it the same as source.env).
mmtel-bundled:
	@mkdir -p bin
	@test "$$(go list -m -f '{{.Version}}' github.com/Easy5GCore/EasyCore-MMTel)" = "$(MMTEL_TAG)" || { echo "go.mod and packaging/mmtel/source.env pin different EasyCore-MMTel tags"; exit 1; }
	CGO_ENABLED=0 go build -trimpath -ldflags '$(MMTEL_LDFLAGS)' -o bin/easyims-mmtel github.com/Easy5GCore/EasyCore-MMTel/cmd/easyims-mmtel
	@test "$$(bin/easyims-mmtel -version)" = "easyims-mmtel $(MMTEL_TAG) $(MMTEL_REF) schema $$(echo $(MMTEL_TAG) | cut -d. -f2)" || { echo "the bundled build does not report the pinned tag"; exit 1; }

# The built-in SMSC: VectorCore SMSC with EasyIMS's patches (ADR-0027).
smsc:
	@packaging/vectorcore-smsc/build.sh bin/vectorcore-smsc

smsc-test:
	@packaging/vectorcore-smsc/build.sh bin/vectorcore-smsc --test

# The built-in MMSC: VectorCore MMSC with EasyIMS's patches (ADR-0030).
mmsc:
	@packaging/vectorcore-mmsc/build.sh bin/vectorcore-mmsc

mmsc-test:
	@packaging/vectorcore-mmsc/build.sh bin/vectorcore-mmsc --test

vet:
	go vet ./...

lint: vet
	@command -v staticcheck >/dev/null && staticcheck ./... || echo "staticcheck not installed; skipped"

# dist builds the release tarball: extract it on the target and run
# sudo ./install.sh.
DIST := dist/easyims-$(VERSION)-linux-amd64
dist: build mmtel-bundled
	rm -rf $(DIST) $(DIST).tar.gz
	mkdir -p $(DIST)/bin $(DIST)/packaging
	cp bin/easyims-api bin/easyims-agent bin/easyimsctl bin/vectorcore-smsc bin/vectorcore-mmsc bin/easyims-chfgw bin/easyims-mm1 $(DIST)/bin/
	cp -r packaging/systemd packaging/etc packaging/sql packaging/pyhss $(DIST)/packaging/
	[ ! -d packaging/observability ] || cp -r packaging/observability $(DIST)/packaging/
	mkdir -p $(DIST)/kamailio
	cp -r packaging/kamailio/build-pcscf-modules.sh packaging/kamailio/pcscf-location-reset packaging/kamailio/scscf-profile-reset packaging/kamailio/upstream packaging/kamailio/patches $(DIST)/kamailio/
	mkdir -p $(DIST)/packaging/vectorcore-smsc $(DIST)/packaging/vectorcore-mmsc $(DIST)/packaging/frr $(DIST)/packaging/coredump
	install -m 0755 packaging/frr/install-frr.sh $(DIST)/packaging/frr/
	install -m 0755 packaging/coredump/setup-coredump.sh $(DIST)/packaging/coredump/
	install -m 0755 packaging/answers.sh $(DIST)/packaging/answers.sh
	cp packaging/vectorcore-smsc/install-smsc.sh $(DIST)/packaging/vectorcore-smsc/
	cp packaging/vectorcore-mmsc/install-mmsc.sh $(DIST)/packaging/vectorcore-mmsc/
	mkdir -p $(DIST)/mmtel $(DIST)/packaging/mmtel
	install -m 0755 bin/easyims-mmtel $(DIST)/mmtel/easyims-mmtel
	install -m 0755 packaging/mmtel/install-mmtel.sh $(DIST)/packaging/mmtel/
	install -m 0644 packaging/mmtel/source.env $(DIST)/packaging/mmtel/
	install -m 0755 packaging/install.sh $(DIST)/install.sh
	echo $(VERSION) > $(DIST)/VERSION
	@if [ "$(OFFLINE)" = 1 ]; then \
		kid=$$(packaging/kamailio/build-pcscf-modules.sh --print-id) || exit 1; \
		pid=$$(packaging/pyhss/install-pyhss.sh --print-id) || exit 1; \
		[ -f "$(KAMAILIO_PREBUILT)/$$kid.tar.gz" ] || { echo "OFFLINE=1: no prebuilt Kamailio modules for build $$kid in $(KAMAILIO_PREBUILT): run 'make kamailio-prebuilt' on an Ubuntu 26.04 builder host first"; exit 1; }; \
		[ -f "$(PYHSS_OFFLINE)/$$pid.tar.gz" ] || { echo "OFFLINE=1: no pyHSS bundle $$pid in $(PYHSS_OFFLINE): run 'make pyhss-offline' on an Ubuntu 26.04 builder host first"; exit 1; }; \
		mkdir -p $(DIST)/kamailio/prebuilt $(DIST)/packaging/pyhss/offline; \
		cp $(KAMAILIO_PREBUILT)/$$kid.tar.gz $(KAMAILIO_PREBUILT)/$$kid.tar.gz.sha256 $(KAMAILIO_PREBUILT)/$$kid.pkgs $(KAMAILIO_PREBUILT)/$$kid.kamailio $(DIST)/kamailio/prebuilt/; \
		cp $(PYHSS_OFFLINE)/$$pid.tar.gz $(PYHSS_OFFLINE)/$$pid.tar.gz.sha256 $(PYHSS_OFFLINE)/$$pid.python $(PYHSS_OFFLINE)/$$pid.pkgs $(DIST)/packaging/pyhss/offline/; \
		echo "offline: the prebuilt Kamailio modules $$kid and the pyHSS bundle $$pid are in the release"; \
	fi
	( kam=; if [ "$(OFFLINE)" = 1 ]; then kam=$$(cat $(DIST)/kamailio/prebuilt/*.kamailio); fi; \
	  go run ./cmd/releasetool manifest -dir $(DIST) -product easyims -version $(VERSION) -commit $(COMMIT) \
	    $(if $(filter 1,$(OFFLINE)),-offline) -migrations migrations $(if $(MIN_UPGRADE_FROM),-min-upgrade-from $(MIN_UPGRADE_FROM)) \
	    -requires ubuntu=26.04 $${kam:+-requires kamailio=$$kam} )
	@if [ -n "$$RELEASE_SIGNING_KEY_FILE$$RELEASE_SIGNING_KEY" ]; then \
		go run ./cmd/releasetool sign -in $(DIST)/release.json -out $(DIST)/release.sig; \
	else echo "no RELEASE_SIGNING_KEY_FILE or RELEASE_SIGNING_KEY: the release is unsigned (a node takes it only on the owner's pinned sha256)"; fi
	tar -C dist -czf $(DIST).tar.gz $(notdir $(DIST))
	rm -rf $(DIST)
	@echo $(DIST).tar.gz "($$(du -h $(DIST).tar.gz | cut -f1))"

# openapi regenerates the API description and the web client's types from the handlers.
openapi:
	go run ./cmd/easyims-api -openapi > api/openapi.json
	cd web && npm run gen:api

# kamailio-prebuilt compiles the P-CSCF/S-CSCF modules on THIS host, which must
# be an Ubuntu 26.04 builder with the same kamailio package as the nodes (the
# bundle records it and a node refuses a mismatch). Needs root, the build
# dependencies and internet; it installs nothing here.
kamailio-prebuilt:
	sudo packaging/kamailio/build-pcscf-modules.sh --export $(abspath $(KAMAILIO_PREBUILT))

# pyhss-offline fetches the pinned pyHSS source and builds its Python
# dependencies as wheels on THIS host (an Ubuntu 26.04 builder: the wheels are
# for its Python). Needs root, the build tools and internet; it installs nothing.
pyhss-offline:
	sudo packaging/pyhss/install-pyhss.sh --export $(abspath $(PYHSS_OFFLINE))

# release-keygen makes the release key pair: the private key stays with the
# release engineer (a CI secret), the public key goes to every node's
# /etc/easyims/release-keys.d/ (docs/guides/upgrade.md).
release-keygen:
	go run ./cmd/releasetool keygen -private release-key.pem -public release-key.pub

clean:
	rm -rf bin dist
