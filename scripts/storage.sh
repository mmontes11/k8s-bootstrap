#!/bin/bash

set -euo pipefail

source ./scripts/lib.sh

# see:
# https://github.com/rook/rook/issues/1312

# kernel modules
cat <<EOF | tee /etc/modules-load.d/rook-ceph.conf
rbd
ceph
EOF

modules=(
  rbd
  ceph
)

for i in "${!modules[@]}"; do
  modprobe -- "${modules[$i]}"
done

# TopoLVM kernel modules (thin provisioning) and parity with the Talos
# machineconfig (btrfs, dm-thin-pool). The lvm2 package ships no
# modules-load.d drop-in, so load them explicitly and persist them across
# reboots. Not needed on Raspberry Pi nodes, which run Ceph instead of
# TopoLVM.
# see:
# https://github.com/topolvm/topolvm — "Node OS: Linux with LVM2, specifically
# tested on Ubuntu"; the quickstart (example/Makefile) installs lvm2 and
# thin-provisioning-tools on the host.

if ! is_raspberry_pi; then
  cat <<EOF | tee /etc/modules-load.d/topolvm.conf
dm-thin-pool
btrfs
EOF

  topolvm_modules=(
    dm-thin-pool
    btrfs
  )

  for i in "${!topolvm_modules[@]}"; do
    modprobe -- "${topolvm_modules[$i]}"
  done
fi

sysctl --system