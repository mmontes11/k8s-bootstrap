## kboot join kubeadm

Generate the kubeadm join configuration for a node

```
kboot join kubeadm [flags]
```

### Options

```
      --api-server-endpoint string   API server endpoint used to bootstrap the Node. For example: 10.0.0.20:6443.Derived from the current kubeconfig context when not provided.
      --ca-cert-hash string          CA certificate hash used to bootstrap the Node. Derived from the cluster CA when not provided.
      --config-path string           Path where the join configuration will be written. For example: config/kubeadm-join.yaml.If not provided, stdout is used.
  -h, --help                         help for kubeadm
      --label-key string             Label key to be added to the Node.
      --label-value string           Label value to be added to the Node.
      --taint string                 Taint to be added to the Node.
      --target-node string           Address of the node to copy the join configuration to. The configuration is copied over SSH/SFTP; --target-path is required.
      --target-path string           Path the join configuration is copied to on the target node. Requires --target-node.
      --token string                 Token used to bootstrap the Node. A bootstrap token is created in the cluster when not provided, generated locally without creating the Secret in --dry-run mode.
```

### Options inherited from parent commands

```
      --dry-run            Generate the configuration files as usual without copying them to the target node or mutating the cluster
      --log-level string   Log level of the timestamped stdout logs: debug, info, warn or error (default "info")
```

### SEE ALSO

* [kboot join](kboot_join.md)	 - Join a node to a cluster

