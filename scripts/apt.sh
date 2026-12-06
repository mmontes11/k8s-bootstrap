#!/bin/bash

set -euo pipefail

source ./scripts/lib.sh

apt update
apt upgrade -y

apt purge -y systemd-timesyncd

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
  lvm2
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
  thin-provisioning-tools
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
