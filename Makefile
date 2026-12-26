# Release builds are tagged vX.Y.Z; match only those so older tags (EasyIMS has
# baseline-2026-12-13) never name a build. With no v-tag it falls back to the commit.
VERSION ?= $(shell git describe --tags --match 'v*' --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS := -s -w -X github.com/paulmataruso/easyims/internal/version.Version=$(VERSION) -X github.com/paulmataruso/easyims/internal/version.Commit=$(COMMIT)
GOFLAGS := -trimpath
BINS    := easyims-api easyims-agent easyimsctl easyims-mmtel easyims-chfgw easyims-mm1

.PHONY: all build web go smsc smsc-test mmsc mmsc-test vet lint clean dist

all: build

build: web go smsc mmsc

go:
	@mkdir -p bin
	@for b in $(BINS); do CGO_ENABLED=0 go build $(GOFLAGS) -ldflags '$(LDFLAGS)' -o bin/$$b ./cmd/$$b || exit 1; done

web:
	@if [ -f web/package.json ]; then cd web && npm ci && npm run build; fi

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
dist: build
	rm -rf $(DIST) $(DIST).tar.gz
	mkdir -p $(DIST)/bin $(DIST)/packaging
	cp bin/easyims-api bin/easyims-agent bin/easyimsctl bin/vectorcore-smsc bin/vectorcore-mmsc bin/easyims-mmtel bin/easyims-chfgw bin/easyims-mm1 $(DIST)/bin/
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
	install -m 0755 packaging/install.sh $(DIST)/install.sh
	echo $(VERSION) > $(DIST)/VERSION
	tar -C dist -czf $(DIST).tar.gz $(notdir $(DIST))
	rm -rf $(DIST)
	@echo $(DIST).tar.gz

clean:
	rm -rf bin dist
