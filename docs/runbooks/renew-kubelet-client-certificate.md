# Renew a worker node's kubelet client certificate

Worker nodes join the Talos control-plane as Ubuntu machines. On join, the
kubelet performs TLS bootstrap and mints its **own** node client certificate
(subject `O=system:nodes, CN=system:node:<name>`), signed by the cluster CA.
Together with its private key it is stored combined in
`/var/lib/kubelet/pki/kubelet-client-current.pem` and is valid for one year.

This certificate is **not** a copy of the control-plane certificate and does not
track control-plane rotations. It is the node's own identity and expires on its
own schedule. On some kubelet versions the kubelet does not rotate it by itself
(the serving certificate, stored the same way, is rotated; the client certificate
is not). When it expires the kubelet can no longer authenticate to the API
server: the node goes `NotReady` and `KubeClientCertificateExpiration` fires
against the control-plane.

Renew it through the Certificates API. The script re-uses the node's existing
private key and subject (both embedded in the certificate request), submits the
request, **approves it explicitly** and installs the signed certificate in the
same combined layout, then restarts the kubelet. (The built-in node client
auto-approver only fires for a request submitted by the node's own identity; one
created by an operator's kubectl is not, so the script approves it itself -- this
needs the `approve` permission on `certificatesigningrequests`, i.e.
cluster-admin or a role granting it.) It is idempotent and the private key never
leaves the node:

```bash
TARGET_NODE=<host> ./scripts/kubelet-client-rotate.sh
```

Useful variations:

```bash
# Validate the mechanism on one node first: submits (and then deletes) the
# certificate request, confirms it is signed, but does not touch the kubelet.
TARGET_NODE=<host> DRY_RUN=1 ./scripts/kubelet-client-rotate.sh

# Override the k8s node name (defaults to the node's hostname).
TARGET_NODE=<host> NODE_NAME=<k8s-node-name> ./scripts/kubelet-client-rotate.sh
```

The script prints the old and new certificate subject and `notAfter` so you can
confirm the expiry moved into the future. Repeat on each worker node. The
kubelet is restarted, so expect a few seconds of node `NotReady` (running pods
are briefly rescheduled off the node and back).