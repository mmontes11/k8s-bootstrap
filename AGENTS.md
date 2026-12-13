# AGENTS.md

Guidance for AI coding agents working in this repository.

## Project overview

`k8s-bootstrap` ships `kboot`, a CLI that prepares nodes to join a Kubernetes cluster:

- `kboot join kubeadm` renders a kubeadm join configuration — deriving the API server endpoint, the bootstrap token and the CA certificate hash from the cluster — and copies it to the target node over SSH/SFTP.
- `kboot join talos` generates the kubelet configuration files for an Ubuntu node joining a Talos control-plane, copies them to the target node and patches the `kubeconfig-in-cluster` ConfigMap.

The join commands **never execute the join remotely**: preparing the node is the whole scope. Keep that boundary — no change may run `kubeadm join`, `talosctl` apply or anything else that joins a node from the control plane.

## Repository structure

- `main.go` — the `kboot` binary entry point.
- `cmd/kboot/` — the CLI command tree, exposing `NewRootCmd`; `hack/gen_cli_reference/` — the CLI reference generator, which imports it.
- `pkg/` — the join logic: `remotecopy` (SSH/SFTP), `kubeadmconfig`, `talosconfig`.
- `config/` — example and homelab configuration files.
- `test/` — the e2e suite (Ginkgo): provisions real clusters in Docker and runs `kboot` against them.
- `make/deps.mk` — pinned tool versions and local installs under `bin/`.
- `make/dev.mk` — the local development environment: clusters, node and run targets.
- `docs/development.md` — the development guide.

## Make targets

| Target | Purpose |
|---|---|
| `make test` | Run all tests. The e2e suite requires Docker and provisions its environment with the development targets. |
| `make build` / `make lint` / `make docs-cli` / `make release` | Build, lint, generate the CLI reference, test a release locally. |
| `make cluster-talos` / `make cluster-kubeadm` / `make node-ubuntu` | Provision the development clusters and node in Docker. |
| `make run-talos` / `make run-kubeadm` | Run `kboot` against the development environment. |
| `make nodes` | List the nodes of the development clusters (installs kubectl under `bin/` if needed). |
| `make cluster-clean` | Tear the development environment down. |

## Working on the e2e suite

- The suite drives the `make/dev.mk` targets (`cluster-talos`, `node-ubuntu`, `cluster-kubeadm`) with overridden resource names and a temporary `DEV_DIR`. Never inline provisioning commands in Go, and never depend on a tool the machine happens to have: the make targets install `talosctl` and `kind` under `bin/`.
- New development flows belong in make targets first, so they are reproducible by hand, and the suite reuses them.
- The suite cleans up after itself (`cluster-clean` plus removing its temporary directory). Keep it that way, and never leave resources behind on failure paths.

## Conventions

- Tool and image versions are pinned in `make/deps.mk` and tracked by `renovate.json`; bump them there, not in CI.
- Never commit secrets: the suite generates every credential at runtime and removes it afterwards.
- Keep diffs minimal; short imperative commit messages.
