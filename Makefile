# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set)
ifeq (,$(shell go env GOBIN))
GOBIN=$(shell go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

## Tool Binaries
GO ?= go
GOLANGCI_LINT ?= $(LOCALBIN)/golangci-lint
GORELEASER ?= $(LOCALBIN)/goreleaser

## Tool Versions
GOLANGCI_LINT_VERSION ?= v1.60.1
GORELEASER_VERSION ?= v2.2.0
# Module-less `go install` invocations ignore the go directive in go.mod, so pin
# the toolchain to the version declared there to keep tool builds reproducible.
GO_MOD_VERSION := $(shell sed -n 's/^go //p' go.mod)

.PHONY: all
all: help

##@ General

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Test

.PHONY: test
test: ## Run all tests. The integration suite requires Docker and talosctl.
	$(GO) test ./... -count=1 -timeout 30m

##@ Lint

.PHONY: lint
lint: golangci-lint ## Lint.
	GOTOOLCHAIN=go$(GO_MOD_VERSION) $(GOLANGCI_LINT) run

##@ Documentation

CLI_REFERENCE_DIR ?= docs/cli-reference

.PHONY: docs-cli
docs-cli: ## Generate the CLI reference under docs/cli-reference.
	$(GO) run ./hack/gen_cli_reference --output-dir=$(CLI_REFERENCE_DIR)

##@ Release

.PHONY: release
release: goreleaser ## Test release locally.
	$(GORELEASER) release --snapshot --clean

##@ Run

RUN_KUBEADM_FLAGS ?= \
	--config-path=config/kubeadm-join.storage.yaml \
	--label-key=node.mmontes.io/type \
	--label-value=storage \
	--taint=node.mmontes.io/storage

.PHONY: run-kubeadm
run-kubeadm: ## Run kboot join kubeadm with RUN_KUBEADM_FLAGS.
	$(GO) run ./cmd/kboot join kubeadm $(RUN_KUBEADM_FLAGS)

RUN_TALOS_FLAGS ?= \
	--control-plane=10.0.0.12 \
	--target-node=10.0.0.30 \
	--kubelet-extra-args="--node-labels=node.mmontes.io/type=compute --register-with-taints=node.mmontes.io/type=compute:NoSchedule"

.PHONY: run-talos
run-talos: ## Run kboot join talos with RUN_TALOS_FLAGS.
	$(GO) run ./cmd/kboot join talos $(RUN_TALOS_FLAGS)

##@ Build

.PHONY: build
build: ## Build the kboot binary.
	$(GO) build -o bin/kboot ./cmd/kboot

##@ Dependencies

.PHONY: golangci-lint
golangci-lint: $(GOLANGCI_LINT) ## Download golangci-lint locally if necessary.
$(GOLANGCI_LINT): $(LOCALBIN)
	GOTOOLCHAIN=go$(GO_MOD_VERSION) GOBIN=$(LOCALBIN) $(GO) install github.com/golangci/golangci-lint/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

.PHONY: goreleaser
goreleaser: $(GORELEASER) ## Download goreleaser locally if necessary.
$(GORELEASER): $(LOCALBIN)
	GOBIN=$(LOCALBIN) $(GO) install github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION)

