# Tool dependencies, modeled on mariadb-operator's make/deps.mk: every external
# tool is pinned to a version here, installed under LOCALBIN when missing, and
# tracked by renovate.json. The cluster and node targets in make/dev.mk use
# these binaries, so a developer (or the e2e suite) only needs make, go and
# docker on the machine.

##@ Dependencies

## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

## Tool Binaries
GO ?= go
DOCKER ?= docker
KIND ?= $(LOCALBIN)/kind
KUBECTL ?= $(LOCALBIN)/kubectl
TALOSCTL ?= $(LOCALBIN)/talosctl
GOLANGCI_LINT ?= $(LOCALBIN)/golangci-lint
GORELEASER ?= $(LOCALBIN)/goreleaser

## Tool Versions
KIND_VERSION ?= v0.33.0
# The development clusters run Kubernetes 1.37 (the kind node image and the
# Talos default), so kubectl tracks the same minor version.
KUBECTL_VERSION ?= v1.37.1
TALOSCTL_VERSION ?= v1.14.7
GOLANGCI_LINT_VERSION ?= v1.60.1
GORELEASER_VERSION ?= v2.2.0
# Module-less `go install` invocations ignore the go directive in go.mod, so pin
# the toolchain to the version declared there to keep tool builds reproducible.
GO_MOD_VERSION := $(shell sed -n 's/^go //p' go.mod)
GO_OS := $(shell $(GO) env GOOS)
GO_ARCH := $(shell $(GO) env GOARCH)

.PHONY: deps
deps: kind talosctl ## Install the development dependencies (kind and talosctl).

.PHONY: kind
kind: $(KIND) ## Download kind locally if necessary.
$(KIND): | $(LOCALBIN)
	curl -fsSL "https://kind.sigs.k8s.io/dl/$(KIND_VERSION)/kind-$(GO_OS)-$(GO_ARCH)" -o $(KIND)
	chmod +x $(KIND)

.PHONY: kubectl
kubectl: $(KUBECTL) ## Download kubectl locally if necessary.
$(KUBECTL): | $(LOCALBIN)
	curl -fsSL "https://dl.k8s.io/release/$(KUBECTL_VERSION)/bin/$(GO_OS)/$(GO_ARCH)/kubectl" -o $(KUBECTL)
	chmod +x $(KUBECTL)

.PHONY: talosctl
talosctl: $(TALOSCTL) ## Download talosctl locally if necessary.
$(TALOSCTL): | $(LOCALBIN)
	curl -fsSL "https://github.com/siderolabs/talos/releases/download/$(TALOSCTL_VERSION)/talosctl-$(GO_OS)-$(GO_ARCH)" -o $(TALOSCTL)
	chmod +x $(TALOSCTL)

.PHONY: golangci-lint
golangci-lint: $(GOLANGCI_LINT) ## Download golangci-lint locally if necessary.
$(GOLANGCI_LINT): | $(LOCALBIN)
	GOTOOLCHAIN=go$(GO_MOD_VERSION) GOBIN=$(LOCALBIN) $(GO) install github.com/golangci/golangci-lint/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

.PHONY: goreleaser
goreleaser: $(GORELEASER) ## Download goreleaser locally if necessary.
$(GORELEASER): | $(LOCALBIN)
	GOBIN=$(LOCALBIN) $(GO) install github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION)
