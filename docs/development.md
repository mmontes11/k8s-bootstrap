# Development guide

How to run the `kboot` join commands against local clusters, and how to reproduce the e2e suite by hand.

## Prerequisites

- **Docker** — every cluster and node runs as a local container.
- **Go** (the version of the `go` directive of `go.mod`) and **make**.
- Nothing else: `talosctl` and `kind` are pinned in `make/deps.mk` and installed under `bin/` by the make targets.

## Quick start

```bash
make cluster-talos   # Talos control-plane cluster in Docker
make node-ubuntu     # Ubuntu container simulating a node to join
make run-talos       # kboot join talos against both
make run-kubeadm     # kboot join kubeadm against both
make cluster-clean   # tear everything down
```

## The development environment

All state lives in `.dev/` (gitignored; safe to delete between runs — every target regenerates what it needs):

| Target | What it provisions |
|---|---|
| `cluster-talos` | A single-control-plane Talos cluster, publishing the Kubernetes API on `127.0.0.1:6443` and the Talos API on `127.0.0.1:50000`. Writes the `talosconfig` and the `kubeconfig` to `.dev/`, rewritten for `127.0.0.1` (the versions talosctl generated are kept as `*.original`). |
| `node-ubuntu` | An Ubuntu container running sshd on a dedicated Docker network — no host port is published, so it cannot collide with an SSH daemon on the machine. Generates the SSH credentials at runtime into `.dev/home/.ssh`, records the node host key in its `known_hosts` and the node address in `.dev/node-address`. |
| `cluster-kubeadm` | A kind cluster (kubeadm) to validate generated join configurations against; kubeconfig in `.dev/kind-kubeconfig`. |
| `run-talos` / `run-kubeadm` | `kboot join talos` / `kboot join kubeadm` against the development environment, with the `.dev/` credentials (`HOME`, `TALOSCONFIG` and `KUBECONFIG` pointed at `.dev/`). |
| `cluster-clean` | Destroys all of the above. |

The node is never joined to a cluster: the `kboot` join commands **prepare** a node — they copy the kubelet/kubeadm configuration files and patch the `kubeconfig-in-cluster` ConfigMap — and running the actual join stays an operator step. The development environment behaves the same way: after `make run-talos` or `make run-kubeadm` the node holds everything a joining kubelet needs, but it does not join by itself.

No LoadBalancer (MetalLB or similar) is needed: `kboot` talks to the API ports published on `127.0.0.1` directly.

## Reproducing the e2e suite by hand

`make test` runs the Ginkgo suite, which provisions its environment with the same targets, overridden with the suite's own resource names and a temporary state directory:

```bash
DEV_DIR=/tmp/kboot-e2e
make cluster-talos TALOS_CLUSTER_NAME=talos-config-test DEV_DIR=$DEV_DIR
make node-ubuntu NODE_CONTAINER_NAME=talos-config-test-sshd NODE_NETWORK_NAME=talos-config-test-ssh DEV_DIR=$DEV_DIR
make cluster-kubeadm KIND_CLUSTER_NAME=kboot-kubeadm-test DEV_DIR=$DEV_DIR
```

The suite then runs the `kboot` binary against that environment. `TEST_RETAIN=true make test` keeps the environment afterwards; tear it down with:

```bash
make cluster-clean TALOS_CLUSTER_NAME=talos-config-test KIND_CLUSTER_NAME=kboot-kubeadm-test NODE_CONTAINER_NAME=talos-config-test-sshd NODE_NETWORK_NAME=talos-config-test-ssh
```

## Targeting another cluster (homelab)

The run targets default to the development environment. Override the flags — and the credentials environment — to point them elsewhere:

```bash
make run-talos \
  DEV_KBOOT_ENV="HOME=$HOME TALOSCONFIG=$HOME/.talos/config KUBECONFIG=$HOME/.kube/config" \
  RUN_TALOS_FLAGS="--control-plane=10.0.0.12 --target-node=10.0.0.30 --kubelet-extra-args=\"--node-labels=node.mmontes.io/type=compute\""

make run-kubeadm \
  DEV_KBOOT_ENV="HOME=$HOME KUBECONFIG=$HOME/.kube/config" \
  RUN_KUBEADM_FLAGS="--config-path=config/kubeadm-join.storage.yaml --label-key=node.mmontes.io/type --label-value=storage --taint=node.mmontes.io/storage"
```

## Troubleshooting

- **Ports 6443 or 50000 already in use**: another process (or cluster) owns them. `make cluster-clean` first; the ports are fixed by the `--exposed-ports` flag of `cluster-talos`.
- **`host key verification failed` against the node**: the node container was recreated and its host key changed. Re-run `make node-ubuntu` — it regenerates the credentials and the `known_hosts`.
- **The node address is unreachable**: the node network is a Docker bridge and the host reaches container IPs directly on Linux. Docker Desktop on macOS does not route them; run `kboot` from a container attached to the node network instead.
