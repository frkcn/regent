# make check is the gate before every commit.
GO ?= go
STATICCHECK ?= $(GO) run honnef.co/go/tools/cmd/staticcheck@latest
GOVULNCHECK ?= $(GO) run golang.org/x/vuln/cmd/govulncheck@latest

.PHONY: build test check e2e fmt site

# The version regent reports: the nearest tag (v0.1.0-3-gabc1234), or dev without one.
VERSION ?= $(shell git describe --tags --dirty 2>/dev/null | sed 's/^v//' || echo dev)
LDFLAGS = -X main.version=$(if $(VERSION),$(VERSION),dev)

build:
	$(GO) build -ldflags "$(LDFLAGS)" -o bin/regent ./cmd/regent

test:
	$(GO) test ./...

fmt:
	gofmt -w .

check:
	@test -z "$$(gofmt -l .)" || { echo "gofmt needed:"; gofmt -l .; exit 1; }
	$(GO) vet ./...
	$(STATICCHECK) ./...
	$(GO) test -race ./...
	$(GOVULNCHECK) ./...

# Boots real VMs with Apple container: macOS on Apple silicon only. Add
# REGENT_E2E_TAILSCALE=1 to finish the Tailscale sign-in too (you sign in at the link it
# opens; it leaves a device to delete).
e2e: build
	$(GO) test -tags e2e -count=1 -timeout 30m ./e2e/...

# The marketing page and docs (site/, published at https://regent.c4n.dev), on http://localhost:4321.
site:
	cd site && pnpm install && pnpm dev
