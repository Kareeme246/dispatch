BINARY ?= dispatch
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.1.0-dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)
GOLANGCI_LINT ?= golangci-lint
INSTALL_DIR ?= $(HOME)/.local/bin

.PHONY: fmt fmt-check vet lint test test-e2e build check dev

fmt:
	gofmt -w .

fmt-check:
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then \
		echo "Unformatted Go files:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

vet:
	go vet ./...

lint:
	$(GOLANGCI_LINT) run ./...

test:
	go test -race -count=1 ./...

test-e2e:
	go test -race -count=1 -v ./internal/e2e/...

build:
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/dispatch

check: fmt-check vet lint test

dev:
	@mkdir -p $(INSTALL_DIR)
	CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o $(INSTALL_DIR)/.dispatch.dev ./cmd/dispatch
	@mv -f $(INSTALL_DIR)/.dispatch.dev $(INSTALL_DIR)/dispatch
	@$(INSTALL_DIR)/dispatch daemon stop >/dev/null 2>&1 || true
	@$(INSTALL_DIR)/dispatch daemon start >/dev/null
	@echo "dispatch $(VERSION) installed to $(INSTALL_DIR)/dispatch; daemon restarted"
