VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS := -s -w -X github.com/paulmataruso/easyims/internal/version.Version=$(VERSION) -X github.com/paulmataruso/easyims/internal/version.Commit=$(COMMIT)
GOFLAGS := -trimpath
BINS    := easyims-api easyims-agent easyimsctl

.PHONY: all build web go vet lint clean dist

all: build

build: web go

go:
	@mkdir -p bin
	@for b in $(BINS); do CGO_ENABLED=0 go build $(GOFLAGS) -ldflags '$(LDFLAGS)' -o bin/$$b ./cmd/$$b || exit 1; done

web:
	@if [ -f web/package.json ]; then cd web && npm ci && npm run build; fi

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
	cp bin/easyims-api bin/easyims-agent bin/easyimsctl $(DIST)/bin/
	cp -r packaging/systemd packaging/etc packaging/sql packaging/pyhss $(DIST)/packaging/
	[ ! -d packaging/observability ] || cp -r packaging/observability $(DIST)/packaging/
	mkdir -p $(DIST)/kamailio
	cp -r packaging/kamailio/build-pcscf-modules.sh packaging/kamailio/pcscf-location-reset packaging/kamailio/upstream packaging/kamailio/patches $(DIST)/kamailio/
	install -m 0755 packaging/install.sh $(DIST)/install.sh
	echo $(VERSION) > $(DIST)/VERSION
	tar -C dist -czf $(DIST).tar.gz $(notdir $(DIST))
	rm -rf $(DIST)
	@echo $(DIST).tar.gz

clean:
	rm -rf bin dist
