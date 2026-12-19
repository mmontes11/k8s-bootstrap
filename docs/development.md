# Development guide

How to run the `kboot` join commands against local clusters, and how to reproduce the e2e suite by hand.

## Prerequisites

- **Docker** — every cluster and node runs as a local container.
- **Go** (the version of the `go` directive of `go.mod`) and **make**.
- Nothing else: `talosctl` is pinned in `make/deps.mk` and installed under `bin/` by the make targets.

## Quick start

```bash
make cluster-talos   # Talos control-plane cluster in Docker
make node-ubuntu     # Ubuntu container simulating a node to join
make run-talos       # kboot join talos against both
make run-kubeadm     # kboot join kubeadm against both
make cluster-delete  # tear everything down
```

## The development environment

All state lives in `.dev/` (gitignored; every target regenerates what it needs, so each target is safe to re-run on top of a previous run, and safe to wipe between runs):

| Target | What it provisions |
|---|---|
| `cluster-talos` | A single-control-plane Talos cluster, publishing the Kubernetes API on `127.0.0.1:6443` and the Talos API on `127.0.0.1:50000`. The Docker network `kboot-talos` gets its subnet allocated by Docker itself, so it never overlaps with a network already on the machine. Writes the `talosconfig` and the `kubeconfig` to `.dev/`, rewritten for `127.0.0.1` (the versions talosctl generated are kept as `*.original`). |
| `node-ubuntu` | An Ubuntu container running sshd on a dedicated Docker network — no host port is published, so it cannot collide with an SSH daemon on the machine. The image is built from `docker/node/Dockerfile`, so sshd and its dependencies are installed at build time, not at startup. Generates the SSH credentials at runtime into `.dev/home/.ssh`, records the node host key in its `known_hosts` and the node address in `.dev/node-address`. |
| `run-talos` | `kboot join talos` against the development environment, with the `.dev/` credentials (`HOME`, `TALOSCONFIG` and `KUBECONFIG` pointed at `.dev/`). |
| `run-kubeadm` | `kboot join kubeadm` against the development environment, with the `.dev/` credentials; writes the join configuration to `.dev/kubeadm-join.yaml` and copies it to the node. |
| `cluster-info` | Prints the `KUBECONFIG` and `TALOSCONFIG` paths of the development environment, ready to export. |
| `cluster-delete` | Destroys all of the above and removes `.dev/`, so the next run starts from a clean state. |

The node is never joined to a cluster: the `kboot` join commands **prepare** a node — they copy the kubelet/kubeadm configuration files and patch the `kubeconfig-in-cluster` ConfigMap — and running the actual join stays an operator step. The development environment behaves the same way: after `make run-talos` the node holds everything a joining kubelet needs, but it does not join by itself.

No LoadBalancer (MetalLB or similar) is needed: `kboot` talks to the API ports published on `127.0.0.1` directly. `cluster-talos` checks `127.0.0.1:6443` and `127.0.0.1:50000` before provisioning anything and fails immediately if either is already in use, so a conflicting cluster or process cannot leave a half-created cluster behind.

## Verifying the environment

The kubeconfig is standard, so a plain `kubectl` on the machine lists the nodes of the Talos cluster:

```bash
kubectl --kubeconfig .dev/kubeconfig get nodes -o wide
```

```text
NAME                       STATUS   ROLES           AGE   VERSION   INTERNAL-IP   EXTERNAL-IP   OS-IMAGE          KERNEL-VERSION          CONTAINER-RUNTIME
kboot-talos-controlplane-1  Ready   control-plane   4m    v1.37.1   172.24.0.2    <none>        Talos (v1.14.7)   6.18.65-talos (amd64)   containerd://2.3.7
```

After `make run-talos` the node lists show the control planes only: the Ubuntu node never appears there, because `kboot` prepares a node but never executes the join. Verify the preparation itself instead — `join talos` patched the in-cluster kubeconfig ConfigMap, so its `server` entry now points at the control plane:

```bash
kubectl --kubeconfig .dev/kubeconfig get configmap kubeconfig-in-cluster -n kube-system -o jsonpath='{.data.kubeconfig}' | grep server:
```

## Reproducing the e2e suite by hand

`make test` runs the Ginkgo suite, which provisions its environment with the same targets, overridden with the suite's own resource names and a temporary state directory:

```bash
DEV_DIR=/tmp/kboot-e2e
make cluster-talos TALOS_CLUSTER_NAME=kboot-test DEV_DIR=$DEV_DIR
make node-ubuntu NODE_CONTAINER_NAME=kboot-test-sshd NODE_NETWORK_NAME=kboot-test-ssh DEV_DIR=$DEV_DIR
```

The suite then runs the `kboot` binary against that environment — including the `join kubeadm` configuration, whose bootstrap handshake it validates against the same Talos cluster. `TEST_RETAIN=true make test` keeps the environment afterwards; tear it down with:

```bash
make cluster-delete TALOS_CLUSTER_NAME=kboot-test NODE_CONTAINER_NAME=kboot-test-sshd NODE_NETWORK_NAME=kboot-test-ssh DEV_DIR=$DEV_DIR
```

## Targeting another cluster (homelab)

The run targets point at the development environment. To run `kboot` against another cluster, run the binary directly with the credentials and flags of that cluster:

```bash
HOME=$HOME TALOSCONFIG=$HOME/.talos/config KUBECONFIG=$HOME/.kube/config \
  bin/kboot join talos --control-plane=10.0.0.12 --target-node=10.0.0.30 --kubelet-extra-args="--node-labels=node.mmontes.io/type=compute"
```

## Troubleshooting

- **Ports 6443 or 50000 already in use**: another process (or cluster) owns them. `make cluster-delete` first; the ports are fixed by the `--exposed-ports` flag of `cluster-talos`.
- **`certificate signed by unknown authority` against the control plane**: `.dev/` holds the credentials of a cluster that no longer runs. `make cluster-delete` removes `.dev/` along with the clusters; provision again.
- **`host key verification failed` against the node**: the node image was rebuilt and its host key changed. Re-run `make node-ubuntu` — it regenerates the credentials and the `known_hosts`.
- **The node address is unreachable**: the node network is a Docker bridge and the host reaches container IPs directly on Linux. Docker Desktop on macOS does not route them; run `kboot` from a container attached to the node network instead.
