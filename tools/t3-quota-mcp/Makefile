BINARY   := t3-quota-mcp
BIN_DIR  := bin
DIST_DIR := dist
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.2.0)
LDFLAGS  := -s -w -X main.ServerVersion=$(VERSION)
GOFLAGS  := -trimpath
export CGO_ENABLED := 0

PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64

.PHONY: all run mcp build install test test-short vet fmt release clean help

all: vet test build ## Vet, test and build

help: ## List targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "}{printf "  %-12s %s\n",$$1,$$2}'

run: ## Run as a script (no binary), e.g. make run ARGS="--recommend"
	go run . $(ARGS)

mcp: ## Run the MCP stdio server from source
	go run . --mcp

build: ## Compile ./bin/t3-quota-mcp (static, no CGO)
	@mkdir -p $(BIN_DIR)
	go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/$(BINARY) .

install: ## Install into $(go env GOPATH)/bin
	go install $(GOFLAGS) -ldflags "$(LDFLAGS)" .

test: ## Run all tests
	go test -count=1 ./...

test-short: ## Run tests without the subprocess end-to-end test
	go test -count=1 -short ./...

vet: ## go vet + gofmt check
	go vet ./...
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed:"; gofmt -l .; exit 1)

fmt: ## Format sources
	gofmt -w .

release: ## Cross-compile for all PLATFORMS into ./dist
	@mkdir -p $(DIST_DIR)
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; ext=; [ $$os = windows ] && ext=.exe; \
		out=$(DIST_DIR)/$(BINARY)-$$os-$$arch$$ext; \
		echo "building $$out"; \
		GOOS=$$os GOARCH=$$arch go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o $$out . || exit 1; \
	done

clean: ## Remove build outputs
	rm -rf $(BIN_DIR) $(DIST_DIR)
