# Add a worker node to an existing Talos cluster

Generate the Kubernetes configuration files from the Talos control-plane and copy them to the target node:

```bash
kboot talos-config \
  --control-plane <host> \
  --target-node <host> \
  --kubelet-extra-args "--node-labels=node.mmontes.io/type=<type> --register-with-taints=node.mmontes.io/type=<type>:NoSchedule"
```

The command is idempotent: running it again against an already-configured node copies the files unchanged and skips the ConfigMap patch.

Run this command __in the target node__ to join the cluster:

```bash
sudo \
SKIP_KUBEADM_JOIN="true" \
bash node.sh
```