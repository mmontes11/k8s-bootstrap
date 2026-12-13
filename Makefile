SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

include make/deps.mk
include make/dev.mk

##@ General

.PHONY: all
all: help

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Test

.PHONY: test
test: ## Run all tests. The integration suite requires Docker; it provisions the clusters and the node it tests with the make/dev.mk targets.
	$(GO) test ./... -count=1 -timeout 30m

##@ Lint

.PHONY: lint
lint: golangci-lint ## Lint.
	GOTOOLCHAIN=go$(GO_MOD_VERSION) $(GOLANGCI_LINT) run

##@ Documentation

.PHONY: docs-cli
docs-cli: ## Generate the CLI reference under docs/cli-reference.
	$(GO) run ./hack/gen_cli_reference

##@ Release

.PHONY: release
release: goreleaser ## Test release locally.
	$(GORELEASER) release --snapshot --clean

##@ Build

.PHONY: build
build: ## Build the kboot binary.
	$(GO) build -o bin/kboot .
