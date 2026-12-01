# docscan build entry points (spec § Build and install).
#
#   make build            host development build (cgo, your libc)
#   make test             the CI gates, locally
#   make coverage         the spec's per-package coverage floors (issue #18)
#   make matrix           the four acceptance builds, in containers
#   make package          matrix + tarballs + SHA256SUMS under dist/
#
# The matrix always runs in containers (golang:1.26-bookworm for glibc,
# golang:1.26-alpine for musl) so a mac or an Arch box produces the same
# bytes as CI. Containers are build tools only — nothing here ships a
# container image, and the appliance never runs in one (spec § Decisions).

GO      ?= go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X main.version=$(VERSION)
DIST    := dist

.PHONY: build test coverage matrix package clean

build:
	CGO_ENABLED=1 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/docscan ./cmd/docscan

test:
	gofmt_out=$$(gofmt -l cmd internal); test -z "$$gofmt_out" || { echo "gofmt:" $$gofmt_out; exit 1; }
	core=$$(go list ./internal/... | grep -v '/internal/ui$$'); \
	CGO_ENABLED=0 go vet $$core; \
	CGO_ENABLED=0 go build $$core; \
	CGO_ENABLED=0 go test -count=1 $$core
	CGO_ENABLED=1 go vet ./internal/ui ./cmd/...
	CGO_ENABLED=1 go test -race -count=1 ./internal/ui ./cmd/...

matrix:
	VERSION=$(VERSION) ./scripts/build-matrix.sh

coverage:
	./scripts/coverage.sh

package: matrix
	VERSION=$(VERSION) ./scripts/package.sh

clean:
	rm -rf $(DIST) bin
