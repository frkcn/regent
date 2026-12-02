# make check is the gate before every commit (docs/adr/0003-verification.md).
GO ?= go
STATICCHECK ?= $(GO) run honnef.co/go/tools/cmd/staticcheck@latest
GOVULNCHECK ?= $(GO) run golang.org/x/vuln/cmd/govulncheck@latest

.PHONY: build test check e2e fmt site

build:
	$(GO) build -o bin/regent ./cmd/regent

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
# REGENT_E2E_TAILSCALE=1 to include tailnet tests (they leave devices to delete).
e2e: build
	$(GO) test -tags e2e -count=1 -timeout 30m ./e2e/...

# The marketing page and docs (site/, published at https://regent.c4n.dev), on http://localhost:4321.
site:
	cd site && pnpm install && pnpm dev
