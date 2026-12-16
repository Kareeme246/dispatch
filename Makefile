BINARY ?= dispatch
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.1.0-dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)
INSTALL_DIR ?= $(HOME)/.local/bin

.PHONY: fmt lint test test-e2e build check dev

fmt:
	gofmt -w .

lint:
	./scripts/verify.sh lint

test:
	go test -race -count=1 ./...

test-e2e:
	go test -race -count=1 -v ./internal/e2e/...

build:
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/dispatch

check:
	./scripts/verify.sh

dev:
	@mkdir -p $(INSTALL_DIR)
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o $(INSTALL_DIR)/.dispatch.dev ./cmd/dispatch
	@mv -f $(INSTALL_DIR)/.dispatch.dev $(INSTALL_DIR)/dispatch
	@$(INSTALL_DIR)/dispatch daemon stop >/dev/null 2>&1 || true
	@$(INSTALL_DIR)/dispatch daemon start >/dev/null
	@echo "dispatch $(VERSION) installed to $(INSTALL_DIR)/dispatch; daemon restarted"
