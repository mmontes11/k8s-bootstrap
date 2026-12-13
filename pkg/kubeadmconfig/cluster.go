package kubeadmconfig

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	bootstraputil "k8s.io/cluster-bootstrap/token/util"
)

const (
	// BootstrapTokenTTL is how long a created bootstrap token stays valid,
	// the default `kubeadm token create` uses.
	BootstrapTokenTTL = 24 * time.Hour
)

// CACertHash returns the discovery hash of a CA certificate: the sha256 of
// its public key in DER SubjectPublicKeyInfo form, prefixed with the
// "sha256:" algorithm — the value kubeadm expects in the join configuration's
// caCertHashes and the one the former join-config script computed with
// openssl. kubeadm's own implementation lives in cmd/kubeadm/app/util/
// pubkeypin, which is not an importable package, so this mirrors it; the
// join kubeadm e2e suite validates the hash against a real kubeadm cluster,
// so a kubeadm change to the format fails the suite instead of diverging
// silently.
func CACertHash(certPEM []byte) (string, error) {
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return "", errors.New("no PEM block found in the CA certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("error parsing CA certificate: %w", err)
	}
	publicKeyDER, err := x509.MarshalPKIXPublicKey(cert.PublicKey)
	if err != nil {
		return "", fmt.Errorf("error marshaling CA public key: %w", err)
	}
	sum := sha256.Sum256(publicKeyDER)
	return fmt.Sprintf("sha256:%x", sum), nil
}

// NewBootstrapToken generates a bootstrap token with the same generator
// kubeadm's `token create` and `init` use — bootstraputil from
// k8s.io/cluster-bootstrap — together with the Secret that backs it. The
// returned token is "id.secret".
func NewBootstrapToken(now time.Time) (string, *corev1.Secret, error) {
	generated, err := bootstraputil.GenerateBootstrapToken()
	if err != nil {
		return "", nil, fmt.Errorf("error generating bootstrap token: %w", err)
	}
	id, secret, found := strings.Cut(generated, ".")
	if !found {
		return "", nil, fmt.Errorf("generated bootstrap token %q is not in the id.secret format", generated)
	}
	return generated, newBootstrapTokenSecret(id, secret, now), nil
}

// ValidateToken fails when the token is not a valid bootstrap token: the
// check delegates to kubeadm's own validator — bootstraputil, the package
// `kubeadm token create` uses — so the accepted format cannot diverge from
// the one kubeadm accepts. An empty token is fine: one is derived from the
// cluster.
func ValidateToken(token string) error {
	if token != "" && !bootstraputil.IsValidBootstrapToken(token) {
		return errors.New("the token is not a valid bootstrap token: it must be in the id.secret format " +
			"(six lowercase alphanumeric characters, a dot and sixteen), as kubeadm token create prints")
	}
	return nil
}

// newBootstrapTokenSecret builds the bootstrap token Secret `kubeadm token
// create` stores in the cluster for the token. The Secret follows the
// requirements the bootstrap token documentation describes —
// https://kubernetes.io/docs/reference/access-authn-authz/bootstrap-tokens/:
// the bootstrap-token-<id> name in the kube-system namespace, the
// bootstrap.token.kubernetes.io type and the data keys below, which the API
// server's token authenticator expects. kubeadm's own encoder lives in
// cmd/kubeadm/app/apis/bootstraptoken, which is not an importable package, so
// this mirrors the data kubeadm's encodeTokenSecretData writes: the API
// server's bootstrap token authenticator rejects the token unless the
// "token-id" key matches the ID in the bearer token, requires
// "usage-bootstrap-authentication"=true and reads the authenticated groups
// from "auth-extra-groups". The default group is the one `kubeadm token
// create` applies, the one the node bootstrap ClusterRoles are bound to. The
// join kubeadm e2e suite validates the Secret against a real kubeadm cluster,
// so a kubeadm change to this format fails the suite instead of diverging
// silently.
func newBootstrapTokenSecret(id, secret string, now time.Time) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      bootstraputil.BootstrapTokenSecretName(id),
			Namespace: "kube-system",
		},
		Type: corev1.SecretTypeBootstrapToken,
		Data: map[string][]byte{
			"token-id":                       []byte(id),
			"token-secret":                   []byte(secret),
			"description":                    []byte("Created by kboot"),
			"expiration":                     []byte(now.Add(BootstrapTokenTTL).UTC().Format(time.RFC3339)),
			"auth-extra-groups":              []byte("system:bootstrappers:kubeadm:default-node-token"),
			"usage-bootstrap-authentication": []byte("true"),
			"usage-bootstrap-signing":        []byte("true"),
		},
	}
}
