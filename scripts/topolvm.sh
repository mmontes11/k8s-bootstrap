#!/bin/bash

set -euo pipefail

source ./scripts/lib.sh

# see:
# https://github.com/topolvm/topolvm — "Node OS: Linux with LVM2, specifically
# tested on Ubuntu"; the quickstart (example/Makefile) installs lvm2 and
# thin-provisioning-tools on the host.

# Kernel modules required by TopoLVM (thin provisioning) and by parity with
# the Talos machineconfig (btrfs, dm-thin-pool). The lvm2 package ships no
# modules-load.d drop-in, so load them explicitly and persist them across
# reboots.

cat <<EOF | tee /etc/modules-load.d/topolvm.conf
dm-thin-pool
btrfs
EOF

modules=(
  dm-thin-pool
  btrfs
)

for i in "${!modules[@]}"; do
  modprobe -- "${modules[$i]}"
done