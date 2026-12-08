# Upgrade a worker node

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