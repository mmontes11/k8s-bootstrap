#!/bin/bash

set -euo pipefail

API_SERVER_ENDPOINT=$(kubectl config view -o jsonpath='{.clusters[0].cluster.server}' | sed s/'http[s]\?:\/\/'//)
TOKEN=$(kubeadm token create)
CA_CERT_HASH="sha256:$(openssl x509 -pubkey -in /etc/kubernetes/pki/ca.crt | openssl ec -pubin -outform der 2>/dev/null | sha256sum | cut -d' ' -f1)"

echo "Generating kubeadm-join.yaml config..."

kubeadm-join-config --config-path ./config/kubeadm-join.compute.yaml \
  --api-server-endpoint $API_SERVER_ENDPOINT \
  --token $TOKEN \
  --ca-cert-hash $CA_CERT_HASH \
  --label-key node.mmontes.io/type \
  --label-value compute

kubeadm-join-config --config-path ./config/kubeadm-join.compute-small.yaml \
  --api-server-endpoint $API_SERVER_ENDPOINT \
  --token $TOKEN \
  --ca-cert-hash $CA_CERT_HASH \
  --label-key node.mmontes.io/type \
  --label-value compute-small

kubeadm-join-config --config-path ./config/kubeadm-join.storage.yaml \
  --api-server-endpoint $API_SERVER_ENDPOINT \
  --token $TOKEN \
  --ca-cert-hash $CA_CERT_HASH \
  --label-key node.mmontes.io/type \
  --label-value storage \
  --taint node.mmontes.io/storage

# GPU worker: drop-in replacement for the Talos compute-xlarge node. The node
# is named "gpu" but keeps the compute-xlarge label and taint so that existing
# workloads (TopoLVM, GPU operator operands, AI workloads) schedule on it
# without changes.
kubeadm-join-config --config-path ./config/kubeadm-join.gpu.yaml \
  --api-server-endpoint $API_SERVER_ENDPOINT \
  --token $TOKEN \
  --ca-cert-hash $CA_CERT_HASH \
  --label-key node.mmontes.io/type \
  --label-value compute-xlarge \
  --taint node.mmontes.io/type=compute-xlarge

cat << EOF

Generated join configuration files: 
- 'config/kubeadm-join.compute.yaml'
- 'config/kubeadm-join.compute-small.yaml'
- 'config/kubeadm-join.storage.yaml'
- 'config/kubeadm-join.gpu.yaml'

Copy these file to each worker node and run this command to join the cluster:

sudo bash node.sh 'config/kubeadm-join.compute.yaml'

EOF