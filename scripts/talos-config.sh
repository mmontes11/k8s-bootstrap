#!/bin/bash

# Deprecated entry point: kept as a thin wrapper so existing runbooks keep
# working. It maps the former environment-variable interface onto the kboot
# flags and delegates to the CLI, which is the supported interface.

set -euo pipefail

echo "⚠️  DEPRECATED: use 'kboot talos-config' instead." >&2

exec kboot talos-config \
  --control-plane "${TALOS_CONTROLPLANE:-}" \
  --target-node "${TARGET_NODE:-}" \
  --kubelet-extra-args "${KUBELET_EXTRA_ARGS:-}"