package kubeadmconfig

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// BootstrapTokenTTL is how long a created bootstrap token stays valid,
	// the default `kubeadm token create` uses.
	BootstrapTokenTTL = 24 * time.Hour

	// bootstrapTokenCharset is the character set kubeadm bootstrap tokens use.
	bootstrapTokenCharset = "abcdefghijklmnopqrstuvwxyz0123456789"
)

// CACertHash returns the discovery hash of a CA certificate: the sha256 of
// its public key in DER SubjectPublicKeyInfo form, prefixed with the
// "sha256:" algorithm — the value kubeadm expects in the join configuration's
// caCertHashes and the one the former join-config script computed with
// openssl.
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

// NewBootstrapToken generates a bootstrap token in the kubeadm format — a
// 6-character ID and a 16-character secret, both lowercase alphanumeric —
// together with the Secret that backs it. The returned token is "id.secret".
func NewBootstrapToken(now time.Time) (string, *corev1.Secret, error) {
	id, err := randomTokenPart(6)
	if err != nil {
		return "", nil, err
	}
	secret, err := randomTokenPart(16)
	if err != nil {
		return "", nil, err
	}
	return id + "." + secret, newBootstrapTokenSecret(id, secret, now), nil
}

// newBootstrapTokenSecret builds the bootstrap token Secret `kubeadm token
// create` stores in the cluster for the token, matching the data kubeadm's
// encodeTokenSecretData writes: the API server's bootstrap token
// authenticator rejects the token unless the "token-id" key matches the ID
// in the bearer token, requires "usage-bootstrap-authentication"=true and
// reads the authenticated groups from "auth-extra-groups". The default
// group is the one `kubeadm token create` applies, the one the node
// bootstrap ClusterRoles are bound to.
func newBootstrapTokenSecret(id, secret string, now time.Time) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "bootstrap-token-" + id,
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

func randomTokenPart(length int) (string, error) {
	part := make([]byte, length)
	charsetLen := big.NewInt(int64(len(bootstrapTokenCharset)))
	for i := range part {
		n, err := rand.Int(rand.Reader, charsetLen)
		if err != nil {
			return "", fmt.Errorf("error generating bootstrap token: %w", err)
		}
		part[i] = bootstrapTokenCharset[n.Int64()]
	}
	return string(part), nil
}
