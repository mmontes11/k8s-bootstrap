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
TALOSCTL ?= $(LOCALBIN)/talosctl
GOLANGCI_LINT ?= $(LOCALBIN)/golangci-lint
GORELEASER ?= $(LOCALBIN)/goreleaser
GINKGO ?= $(LOCALBIN)/ginkgo

## Tool Versions
TALOSCTL_VERSION ?= v1.14.7
GOLANGCI_LINT_VERSION ?= v1.64.8
GORELEASER_VERSION ?= v2.20.7
# Keep the Ginkgo CLI at the version of the Ginkgo library go.mod declares.
GINKGO_VERSION ?= v2.40.3
# Module-less `go install` invocations ignore the go directive in go.mod, so pin
# the toolchain to the version declared there to keep tool builds reproducible.
GO_MOD_VERSION := $(shell sed -n 's/^go //p' go.mod)
GO_OS := $(shell $(GO) env GOOS)
GO_ARCH := $(shell $(GO) env GOARCH)

.PHONY: deps
deps: talosctl ## Install the development dependencies (talosctl).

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

.PHONY: ginkgo
ginkgo: $(GINKGO) ## Download ginkgo locally if necessary.
$(GINKGO): | $(LOCALBIN)
	GOTOOLCHAIN=go$(GO_MOD_VERSION) GOBIN=$(LOCALBIN) $(GO) install github.com/onsi/ginkgo/v2/ginkgo@$(GINKGO_VERSION)
