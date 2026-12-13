# 🚀 k8s-bootstrap

[![CI](https://github.com/mmontes11/k8s-bootstrap/actions/workflows/ci.yml/badge.svg)](https://github.com/mmontes11/k8s-bootstrap/actions/workflows/ci.yml)
[![Release](https://github.com/mmontes11/k8s-bootstrap/actions/workflows/release.yml/badge.svg)](https://github.com/mmontes11/k8s-bootstrap/actions/workflows/release.yml)

Bootstrap Kubernetes clusters using [kubeadm](https://kubernetes.io/docs/setup/production-environment/tools/kubeadm/create-cluster-kubeadm/).

The workload cluster is bootstrapped by [Flux](https://fluxcd.io/) using the [k8s-infrastructure](https://github.com/mmontes11/k8s-infrastructure) repository.

## Alternative installation flavours

- [k8s-management](https://github.com/mmontes11/k8s-management): Cluster API based installation.
- [k8s-bootstrap-talos](https://github.com/mmontes11/k8s-bootstrap-talos): Talos based installation.

## System compatibility

This Kubernetes installation has been verified on Ubuntu 24.04.

## Node preparation

Execute the provided script on all nodes (both control plane and worker nodes) prior to starting the installation process:

```bash
sudo bash node-prepare.sh
```

Once completed, reboot the node and proceed with the [installation](#installation).

## Installation

Setup the control-plane by running:
```bash
sudo bash control-plane.sh
```

Generate the kubeadm join configuration for each node from the control-plane and copy it to the node in one step — [`kboot`](#kboot) derives the API server endpoint, the bootstrap token and the CA certificate hash from the cluster, and copies the generated configuration to `--target-node` over SSH/SFTP. One invocation per node, with the labels and taint of its node type:

```bash
kboot join kubeadm \
  --target-node <compute-node> \
  --target-path /home/mmontes/kubeadm-join.compute.yaml \
  --label-key node.mmontes.io/type \
  --label-value compute

kboot join kubeadm \
  --target-node <compute-small-node> \
  --target-path /home/mmontes/kubeadm-join.compute-small.yaml \
  --label-key node.mmontes.io/type \
  --label-value compute-small

kboot join kubeadm \
  --target-node <storage-node> \
  --target-path /home/mmontes/kubeadm-join.storage.yaml \
  --label-key node.mmontes.io/type \
  --label-value storage \
  --taint node.mmontes.io/storage
```

Then run this command on the node to join the cluster:
```bash
sudo bash node.sh '/home/mmontes/kubeadm-join.<node-type>.yaml'
``` 

Run this on the control-plane for bootstrapping the [infrastructure](https://github.com/mmontes11/k8s-infrastructure):
```bash
export GITHUB_USER=mmontes11
export GITHUB_REPO=k8s-infrastructure 
export GITHUB_BRANCH=main
export GITHUB_PATH=clusters/homelab
export GITHUB_TOKEN=<your-personal-access-token>
./bootstrap.sh
```

## Add a worker node to an existing Talos cluster

Generate the Kubernetes configuration files from the Talos control-plane and copy them to the target node:

```bash
kboot join talos \
  --control-plane <host> \
  --target-node <host> \
  --kubelet-extra-args "--node-labels=node.mmontes.io/type=<type> --register-with-taints=node.mmontes.io/type=<type>:NoSchedule"
```

The command is idempotent: running it again against an already-configured node changes nothing.

Run this command __in the target node__ to join the cluster:

```bash
sudo \
SKIP_KUBEADM_JOIN="true" \
bash node.sh
```

## Upgrade a worker node

Run the following commands to upgrade containerd and kubelet in a worker node:

```bash
sudo \
UPGRADE="1" \
CONTAINERD_VERSION="2.4.1-2~ubuntu.24.04~noble" \
bash scripts/containerd.sh

sudo \
UPGRADE="1" \
KUBERNETES_VERSION="v1.37" \
KUBERNETES_PKG="1.37.1-1.1" \
bash scripts/kubernetes.sh
```

## kboot

`kboot` is the CLI this repository ships for the cluster join operations — installed by [k8s-tooling](https://github.com/mmontes11/k8s-tooling) — the `join` command has one subcommand per cluster type:

- `kboot join kubeadm` — renders a kubeadm join configuration file for a node. Run it from the control-plane (or any machine with a kubeconfig pointing at the cluster): the API server endpoint, the bootstrap token (created as a Secret, valid for 24 hours) and the CA certificate hash are derived from the cluster with Go libraries — no `kubectl`, `kubeadm` or `openssl` needed. The `--api-server-endpoint`, `--token` and `--ca-cert-hash` flags override the derived values:

```bash
kboot join kubeadm \
  --config-path ./config/kubeadm-join.compute.yaml \
  --label-key node.mmontes.io/type \
  --label-value compute
```

Providing `--target-node <host>` and `--target-path <path>` also copies the generated configuration to the node over SSH/SFTP — the same SSH rules as `kboot join talos`: root access, the host key in `known_hosts`, the SSH agent or the default identity files — so the configuration does not have to be copied by hand. `--config-path` can be omitted — the generated configuration is copied to the node directly — but include it to also keep a local copy:

```bash
kboot join kubeadm \
  --label-key node.mmontes.io/type \
  --label-value compute \
  --target-node 10.0.0.21 \
  --target-path /home/mmontes/kubeadm-join.compute.yaml
```

- `kboot join talos` — generates the kubelet configuration files for an Ubuntu node joining a Talos control-plane, copies them to the target node and patches the kubeconfig-in-cluster ConfigMap. It is idempotent: pointing it at an already-configured node has no side effects:

```bash
kboot join talos \
  --control-plane <host> \
  --target-node <host> \
  --kubelet-extra-args "--node-labels=node.mmontes.io/type=<type> --register-with-taints=node.mmontes.io/type=<type>:NoSchedule"
```

Both `join` subcommands write timestamped progress logs to stdout; `--log-level` selects their verbosity (`debug`, `info`, `warn` or `error`, default `info`). Both fail by returning the error to Cobra, which prints `Error: <message>` on stderr and exits 1. The global `--dry-run` flag generates the configuration files as usual but performs no side effects: the copy to the target node is skipped, `join kubeadm` mocks the bootstrap token locally instead of creating its Secret, and `join talos` skips the kubeconfig-in-cluster ConfigMap patch — each skip is logged:

```bash
kboot join talos --control-plane <host> --target-node <host> --dry-run
```

The full CLI reference — every command, subcommand and flag: [docs/cli-reference/kboot.md](docs/cli-reference/kboot.md).

## Development

The development environment — Talos and kubeadm clusters and an Ubuntu node container in Docker — the `make` targets that provision it and how to reproduce the e2e suite by hand: [docs/development.md](docs/development.md).

## Runbooks

Other operational procedures live in dedicated runbooks:

- [Renew a worker node's kubelet client certificate](docs/runbooks/renew-kubelet-client-certificate.md)
- [Raspberry Pi 5 NVMe storage nodes](docs/runbooks/rpi5-nvme-storage-node.md)

## Kubeconfig

`admin` and `super-admin` kubeconfigs are available in the following control-plane paths:
- `/etc/kubernetes/admin.conf`
- `/etc/kubernetes/super-admin.conf`

This [article](https://raesene.github.io/blog/2024/01/06/when-is-admin-not-admin/) depicts the differences between them.