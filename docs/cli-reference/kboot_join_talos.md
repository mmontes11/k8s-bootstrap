## kboot join talos

Generate the kubelet configuration files for a node joining a Talos control-plane

```
kboot join talos [flags]
```

### Options

```
      --control-plane string        Talos control-plane address (required)
  -h, --help                        help for talos
      --kubelet-extra-args string   Extra arguments appended to the kubelet invocation
      --target-node string          Address of the node to configure (required)
```

### Options inherited from parent commands

```
      --dry-run            Generate the configuration files as usual without copying them to the target node or mutating the cluster
      --log-level string   Log level of the timestamped stdout logs: debug, info, warn or error (default "info")
```

### SEE ALSO

* [kboot join](kboot_join.md)	 - Join a node to a cluster

