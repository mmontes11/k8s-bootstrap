#!/bin/bash

set -euo pipefail

apt update
apt upgrade -y

apt purge -y systemd-timesyncd

# Includes the Ubuntu equivalents of the Talos system extensions configured on
# the current nodes (k8s-management config/talos.yaml), so an Ubuntu node is a
# drop-in replacement for a Talos node:
#   siderolabs/btrfs            -> btrfs-progs
#   siderolabs/iscsi-tools      -> open-iscsi
#   siderolabs/qemu-guest-agent -> qemu-guest-agent
#   siderolabs/util-linux-tools -> util-linux
pkgs=(
  apt-transport-https
  btrfs-progs
  ca-certificates
  chrony
  conntrack
  curl
  gawk
  gdisk
  git
  gnupg
  gpg
  htop
  iotop
  ipset
  ipvsadm
  jq
  libseccomp2
  lsb-release
  net-tools
  nfs-common
  open-iscsi
  openssh-server
  openssl
  parted
  qemu-guest-agent
  sed
  socat
  systemd
  util-linux
  vim
  wget
  zstd
)

# Raspberry Pi-only packages (not installable on other hardware):
if is_raspberry_pi; then
  pkgs+=(linux-raspi rpi-imager)
fi

apt install -y "${pkgs[@]}"

apt autoremove -y
