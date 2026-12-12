package kubeadmconfig

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// ecP256CA and ecP384CA are self-signed test certificates; the expected
	// hashes are the ones the former join-config script computed for them
	// with its openssl pipeline.
	ecP256CA = `-----BEGIN CERTIFICATE-----
MIIBhDCCASugAwIBAgIUD4CNMb1ozMgr72M2GvAV237uLCMwCgYIKoZIzj0EAwIw
GDEWMBQGA1UEAwwNa2Jvb3QtdGVzdC1jYTAeFw0yNjEyMTIxMDIzNTBaFw0zNjEy
MDkxMDIzNTBaMBgxFjAUBgNVBAMMDWtib290LXRlc3QtY2EwWTATBgcqhkjOPQIB
BggqhkjOPQMBBwNCAAQOxFFiCtHE5vXBf1etPLmd+gM9v6pkSIdcOk4c30ZpJYb7
5uu04dyQKQ/VyI4Iepoj5tytAo4rTI3uSlIsP6Y+o1MwUTAdBgNVHQ4EFgQUyIYK
F0CeZU3UNC0O//wCymUt26YwHwYDVR0jBBgwFoAUyIYKF0CeZU3UNC0O//wCymUt
26YwDwYDVR0TAQH/BAUwAwEB/zAKBggqhkjOPQQDAgNHADBEAiAVKeZVjkNH+auL
yMktoUGKYIkNFZRpPc6/5JL2izTI1gIgQamltzOXxoqiOU7ti42OPrtOzIslktsh
IkGI0MtPKCY=
-----END CERTIFICATE-----`
	ecP384CA = `-----BEGIN CERTIFICATE-----
MIIByjCCAVCgAwIBAgIUMNAdRkhkiRZl8jC7oFEt4zM9YHMwCgYIKoZIzj0EAwIw
HDEaMBgGA1UEAwwRa2Jvb3QtdGVzdC1jYS0zODQwHhcNMjYxMjEyMTAyMzUwWhcN
MzYxMjA5MTAyMzUwWjAcMRowGAYDVQQDDBFrYm9vdC10ZXN0LWNhLTM4NDB2MBAG
ByqGSM49AgEGBSuBBAAiA2IABNe46B2oNQdw8UefrE09i+ixuh2Fni2azo1mOmed
eg7hfw4+33+4lNCk3Pol/jzaYk+B9/42Rhh33e33aX7nRMh5a2Lotgdd1WvPJ7bl
phQXOPmLrcVFaNVuYqWxOpZfaKNTMFEwHQYDVR0OBBYEFHVePaRqrjhDjGHsD0pC
mcWpw/AWMB8GA1UdIwQYMBaAFHVePaRqrjhDjGHsD0pCmcWpw/AWMA8GA1UdEwEB
/wQFMAMBAf8wCgYIKoZIzj0EAwIDaAAwZQIxALvWwGdmfdaesvTEq5GgZZNSaHF3
5C3tkIYd5BOwszzEZOnbNqGvNqFdEsb1NlRjSAIwa6oyBQU7ATpShso4CBsQpyir
rDJmjITNFZHCy1j1TuIbE0v7jZekfrFbJj7Sx++C
-----END CERTIFICATE-----`
)

func TestCACertHash(t *testing.T) {
	tests := []struct {
		name    string
		certPEM string
		want    string
		wantErr bool
	}{
		{
			name:    "P-256 certificate",
			certPEM: ecP256CA,
			want:    "sha256:ac31655d728915454267afd3f3bb8a7638800bdd7810af73d9be88349c01e2f5",
		},
		{
			name:    "P-384 certificate",
			certPEM: ecP384CA,
			want:    "sha256:242ac258ab3616b731ff34abf6146fda0173702b1e1e5c87ee95db72614df9a1",
		},
		{
			name:    "not a certificate",
			certPEM: "not a certificate",
			wantErr: true,
		},
		{
			name:    "empty",
			certPEM: "",
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := CACertHash([]byte(tt.certPEM))
			if (err != nil) != tt.wantErr {
				t.Fatalf("CACertHash() error = %v, wantErr %v", err, tt.wantErr)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("CACertHash() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestNewBootstrapToken(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

	token, secret, err := NewBootstrapToken(now)
	if err != nil {
		t.Fatalf("NewBootstrapToken() error = %v", err)
	}

	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		t.Fatalf("token %q is not in the id.secret format", token)
	}
	id, tokenSecret := parts[0], parts[1]

	tokenPattern := regexp.MustCompile(`^[a-z0-9]{6}\.[a-z0-9]{16}$`)
	if !tokenPattern.MatchString(token) {
		t.Errorf("token %q does not match the kubeadm bootstrap token format", token)
	}

	wantSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "bootstrap-token-" + id,
			Namespace: "kube-system",
		},
		Type: corev1.SecretTypeBootstrapToken,
		Data: map[string][]byte{
			"token-id":                       []byte(id),
			"token-secret":                   []byte(tokenSecret),
			"description":                    []byte("Created by kboot"),
			"expiration":                     []byte("2026-12-13T10:00:00Z"),
			"auth-extra-groups":              []byte("system:bootstrappers:kubeadm:default-node-token"),
			"usage-bootstrap-authentication": []byte("true"),
			"usage-bootstrap-signing":        []byte("true"),
		},
	}
	if diff := cmp.Diff(wantSecret, secret); diff != "" {
		t.Errorf("NewBootstrapToken() secret mismatch (-want +got):\n%s", diff)
	}

	otherToken, _, err := NewBootstrapToken(now)
	if err != nil {
		t.Fatalf("NewBootstrapToken() error = %v", err)
	}
	if otherToken == token {
		t.Errorf("NewBootstrapToken() generated the same token twice: %q", token)
	}
}
