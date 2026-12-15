# Common tasks. `make` builds everything into bin/workbench, the web UI and the DuckDB extensions remote imports
# load embedded. The DuckDB driver uses cgo: a C toolchain is needed.

# Pinned, and built with the Go toolchain in use (a prebuilt binary older than the toolchain can't load its packages).
GOLANGCI_LINT ?= go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0

# Stamped into the binaries (internal/buildinfo): the nearest tag, plus commits since and -dirty for local changes.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GO_LDFLAGS := -X github.com/IEP/workbench/internal/buildinfo.version=$(VERSION)

# The DuckDB release the Go driver embeds (github.com/duckdb/duckdb-go/v2 v2.20001.0): extensions must match it.
DUCKDB_VERSION ?= v2.0.1
DUCKDB_EXTENSIONS := httpfs postgres_scanner mysql_scanner
# osx_arm64, osx_amd64, linux_amd64 or linux_arm64, from the host; set it to fetch another platform's.
HOST_OS := $(subst Darwin,osx,$(subst Linux,linux,$(shell uname -s)))
HOST_ARCH := $(subst aarch64,arm64,$(subst x86_64,amd64,$(shell uname -m)))
DUCKDB_PLATFORM ?= $(HOST_OS)_$(HOST_ARCH)
# Embedded by internal/duck (gzipped, by platform); the binary unpacks them into its data directory on first use.
EXTENSION_ROOT := internal/duck/extensions
EXTENSION_DIR := $(EXTENSION_ROOT)/$(DUCKDB_PLATFORM)
EXTENSION_FILES := $(foreach e,$(DUCKDB_EXTENSIONS),$(EXTENSION_DIR)/$(e).duckdb_extension.gz)

.PHONY: all build client install ui extensions gen generate test lint lint-go lint-proto lint-web breaking run dev clean

all: build

## build: the server and CLI, with the web UI and the DuckDB extensions embedded
build: ui extensions
	CGO_ENABLED=1 go build -ldflags '$(GO_LDFLAGS)' -o bin/workbench ./cmd/workbench

## client: workbench-client, the CLI without the server (no cgo, no UI); GOOS/GOARCH cross-compile it
client:
	CGO_ENABLED=0 go build -ldflags '$(GO_LDFLAGS)' -o bin/workbench-client$(if $(filter windows,$(GOOS)),.exe) ./cmd/workbench-client

# Where `go install` puts binaries: GOBIN, else the first GOPATH entry's bin.
INSTALL_DIR = $(or $(shell go env GOBIN),$(firstword $(subst :, ,$(shell go env GOPATH)))/bin)

## install: like build, but into GOBIN (default ~/go/bin)
install: ui extensions
	CGO_ENABLED=1 go install -ldflags '$(GO_LDFLAGS)' ./cmd/workbench
	@echo "installed $(INSTALL_DIR)/workbench"

## ui: the web UI into web/dist (embedded by the next Go build)
ui:
	cd web && bun install --frozen-lockfile && bun run build
	@touch web/dist/.gitkeep

## extensions: the DuckDB extensions remote imports load (httpfs, postgres_scanner, mysql_scanner), gzipped,
## into internal/duck/extensions/<platform> for the next Go build to embed. Downloaded once; `make clean`
## fetches them again.
extensions: $(EXTENSION_FILES)

$(EXTENSION_DIR)/%.duckdb_extension.gz:
	@mkdir -p $(EXTENSION_DIR)
	curl -fsSL https://extensions.duckdb.org/$(DUCKDB_VERSION)/$(DUCKDB_PLATFORM)/$*.duckdb_extension.gz -o $@.tmp
	mv $@.tmp $@

## gen: regenerate code from the protos (Go and TypeScript) and the SQL queries
gen generate:
	buf lint
	buf generate
	go tool sqlc generate

## test: Go tests and the UI's checks
test:
	go test ./...
	cd web && bun run lint

## lint: golangci-lint (.golangci.yml), the protos and the UI; GOLANGCI_LINT picks another binary.
## CI runs lint-go, lint-proto and lint-web as separate jobs.
lint: lint-go lint-proto lint-web

lint-go:
	go vet ./...
	$(GOLANGCI_LINT) run ./...

lint-proto:
	buf lint

# What breaking compares the protos against (any buf input). CI sets it to the pull request's base commit.
BUF_AGAINST ?= .git\#branch=main

## breaking: fail on proto changes that break existing clients (buf.yaml's FILE rules), compared with main
breaking:
	buf breaking --against '$(BUF_AGAINST)'

lint-web:
	cd web && bun run lint

## run: the server, its data in ./.workbench
run: build
	./bin/workbench serve

## dev: the server plus the UI's dev server with hot reload on http://127.0.0.1:5173
dev: extensions
	go run ./cmd/workbench serve & \
	cd web && bun run dev

clean:
	rm -rf bin $(EXTENSION_ROOT)/*/
