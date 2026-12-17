package test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	certificatesv1 "k8s.io/api/certificates/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	// bootstrapNodeName is the node identity of the bootstrap CSR the spec
	// creates with the derived token, the handshake a joining kubelet runs.
	bootstrapNodeName = "kboot-e2e-node"

	// bootstrapTokenGroup is the group the bootstrap token the command
	// creates authenticates in: the group the node bootstrap ClusterRoles
	// bind to.
	bootstrapTokenGroup = "system:bootstrappers:kubeadm:default-node-token"
)

var (
	// apiServerEndpointPattern matches the endpoint of a join configuration.
	apiServerEndpointPattern = regexp.MustCompile(`apiServerEndpoint: "([^"]+)"`)
)

var _ = Describe("join kubeadm against a cluster", func() {
	It("generates a join configuration the cluster accepts", func() {
		By("generating the join configuration against the cluster")
		configPath := filepath.Join(GinkgoT().TempDir(), "kubeadm-join.yaml")
		result := runKubeadmTool([]string{
			"--config-path", configPath,
		}, "KUBECONFIG="+env.kubeconfig)
		Expect(result.exitCode).To(Equal(0), "stderr: %s", result.stderr)
		Expect(result.stdout).To(ContainSubstring("Derived API server endpoint"))
		joinConfig := readJoinConfig(configPath)

		By("hashing the cluster CA certificate the configuration discovers with")
		caPEM := clusterCACertPEM()
		clusterHash, err := clusterCAHash(caPEM)
		Expect(err).NotTo(HaveOccurred())
		Expect(joinConfig).To(ContainSubstring(`"` + clusterHash + `"`))

		By("verifying the endpoint serves a certificate chaining to that CA")
		endpoint := apiServerEndpointPattern.FindStringSubmatch(joinConfig)
		Expect(endpoint).NotTo(BeNil())
		Expect(endpoint[1]).To(HavePrefix(controlPlane + ":"))
		Expect(endpointServesClusterCA(caPEM, endpoint[1])).To(Succeed())

		By("setting up the bootstrap RBAC a kubeadm cluster has")
		ensureBootstrapRBAC()

		By("creating a kubelet bootstrap CSR with the derived token and getting it approved")
		tokenMatch := bootstrapTokenPattern.FindStringSubmatch(joinConfig)
		Expect(tokenMatch).NotTo(BeNil())
		commonName, err := approvedBootstrapCSR(caPEM, tokenMatch[1]+"."+tokenMatch[2])
		Expect(err).NotTo(HaveOccurred())
		Expect(commonName).To(Equal("system:node:" + bootstrapNodeName))

		By("rejecting a token the cluster has no Secret for")
		Expect(bogusTokenCSRRejected(caPEM)).To(HaveOccurred())
	})
})

// clusterClientset builds the admin client of the cluster the join
// configuration is validated against, from the kubeconfig the suite provisioned.
func clusterClientset() *kubernetes.Clientset {
	restConfig, err := clientcmd.BuildConfigFromFlags("", env.kubeconfig)
	Expect(err).NotTo(HaveOccurred())
	clientset, err := kubernetes.NewForConfig(restConfig)
	Expect(err).NotTo(HaveOccurred())
	return clientset
}

// ensureBootstrapRBAC creates the RBAC `kubeadm init` sets up for TLS
// bootstrapping and that a cluster without kubeadm — the Talos control plane
// the suite validates against — does not ship: the bootstrap token group
// bound to the node-bootstrapper role, so the token can create a CSR, and to
// the nodeclient role, so the csrapprover controller auto-approves it. The
// roles are part of the API server's bootstrap policy; the spec creates them
// only when the cluster does not have them.
func ensureBootstrapRBAC() {
	clientset := clusterClientset()
	ensureClusterRole(clientset, "system:node-bootstrapper", []rbacv1.PolicyRule{{
		APIGroups: []string{"certificates.k8s.io"},
		Resources: []string{"certificatesigningrequests"},
		Verbs:     []string{"create", "get", "list", "watch"},
	}})
	ensureClusterRole(clientset, "system:certificates.k8s.io:certificatesigningrequests:nodeclient", []rbacv1.PolicyRule{{
		APIGroups: []string{"certificates.k8s.io"},
		Resources: []string{"certificatesigningrequests/nodeclient"},
		Verbs:     []string{"create"},
	}})
	ensureClusterRoleBinding(clientset, "kubeadm:kubelet-bootstrap", "system:node-bootstrapper")
	ensureClusterRoleBinding(clientset, "kubeadm:node-autoapprove-bootstrap",
		"system:certificates.k8s.io:certificatesigningrequests:nodeclient")
}

// ensureClusterRole creates the ClusterRole when the cluster does not have
// it; the roles of the API server's bootstrap policy exist on every cluster,
// so creation is the exceptional path.
func ensureClusterRole(clientset *kubernetes.Clientset, name string, rules []rbacv1.PolicyRule) {
	_, err := clientset.RbacV1().ClusterRoles().Get(context.Background(), name, metav1.GetOptions{})
	if err == nil {
		return
	}
	if !apierrors.IsNotFound(err) {
		Expect(err).NotTo(HaveOccurred(), "error reading ClusterRole %s", name)
	}
	_, err = clientset.RbacV1().ClusterRoles().Create(context.Background(), &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Rules:      rules,
	}, metav1.CreateOptions{})
	Expect(err).NotTo(HaveOccurred(), "error creating ClusterRole %s", name)
}

// ensureClusterRoleBinding creates the ClusterRoleBinding of the bootstrap
// token group to the given ClusterRole when the cluster does not have it.
func ensureClusterRoleBinding(clientset *kubernetes.Clientset, name, clusterRole string) {
	_, err := clientset.RbacV1().ClusterRoleBindings().Get(context.Background(), name, metav1.GetOptions{})
	if err == nil {
		return
	}
	if !apierrors.IsNotFound(err) {
		Expect(err).NotTo(HaveOccurred(), "error reading ClusterRoleBinding %s", name)
	}
	_, err = clientset.RbacV1().ClusterRoleBindings().Create(context.Background(), &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Subjects: []rbacv1.Subject{{
			Kind: rbacv1.GroupKind,
			Name: bootstrapTokenGroup,
		}},
		RoleRef: rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "ClusterRole",
			Name:     clusterRole,
		},
	}, metav1.CreateOptions{})
	Expect(err).NotTo(HaveOccurred(), "error creating ClusterRoleBinding %s", name)
}

// clusterCACertPEM returns the cluster CA certificate, the one the command
// hashes into the join configuration's caCertHashes.
func clusterCACertPEM() []byte {
	configMap, err := clusterClientset().CoreV1().ConfigMaps("kube-system").Get(
		context.Background(), "kube-root-ca.crt", metav1.GetOptions{})
	Expect(err).NotTo(HaveOccurred())
	Expect(configMap.Data["ca.crt"]).NotTo(BeEmpty())
	return []byte(configMap.Data["ca.crt"])
}

// clusterCAHash returns the discovery hash of a CA certificate PEM: the sha256
// of its public key in DER SubjectPublicKeyInfo form. The test computes it
// independently of the command under test.
func clusterCAHash(caPEM []byte) (string, error) {
	block, _ := pem.Decode(caPEM)
	if block == nil {
		return "", errors.New("no PEM block found in the cluster CA certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("error parsing cluster CA certificate: %w", err)
	}
	publicKeyDER, err := x509.MarshalPKIXPublicKey(cert.PublicKey)
	if err != nil {
		return "", fmt.Errorf("error marshaling cluster CA public key: %w", err)
	}
	sum := sha256.Sum256(publicKeyDER)
	return fmt.Sprintf("sha256:%x", sum), nil
}

// endpointServesClusterCA verifies that the API server endpoint serves a
// certificate chaining to the given CA: what the join configuration's
// caCertHashes discovery validates on a joining node.
func endpointServesClusterCA(caPEM []byte, endpoint string) error {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return errors.New("the cluster CA certificate is not PEM")
	}
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil {
		return err
	}
	conn, err := tls.Dial("tcp", net.JoinHostPort(host, port), &tls.Config{
		RootCAs:    pool,
		ServerName: host,
	})
	if err != nil {
		return fmt.Errorf("error connecting to %s: %w", endpoint, err)
	}
	defer conn.Close()
	if len(conn.ConnectionState().PeerCertificates) == 0 {
		return fmt.Errorf("%s served no certificate", endpoint)
	}
	return nil
}

// bootstrapTokenClientset builds a client that authenticates with the given
// bootstrap token only: the cluster kubeconfig's client certificate would
// otherwise take precedence over the bearer token.
func bootstrapTokenClientset(caPEM []byte, token string) (*kubernetes.Clientset, error) {
	restConfig, err := clientcmd.BuildConfigFromFlags("", env.kubeconfig)
	if err != nil {
		return nil, err
	}
	restConfig.TLSClientConfig.CertFile = ""
	restConfig.TLSClientConfig.KeyFile = ""
	restConfig.TLSClientConfig.CertData = nil
	restConfig.TLSClientConfig.KeyData = nil
	restConfig.TLSClientConfig.CAFile = ""
	restConfig.CAData = caPEM
	restConfig.BearerToken = token
	return kubernetes.NewForConfig(restConfig)
}

// approvedBootstrapCSR creates a kubelet-style bootstrap CSR with the given
// token and waits for the cluster to approve it, returning the common name of
// the issued certificate. This is the TLS bootstrap handshake a joining node
// runs: the token authenticates, the cluster issues the node's client
// certificate.
func approvedBootstrapCSR(caPEM []byte, token string) (string, error) {
	clientset, err := bootstrapTokenClientset(caPEM, token)
	if err != nil {
		return "", err
	}
	csr, err := kubeletBootstrapCSR()
	if err != nil {
		return "", err
	}
	created, err := clientset.CertificatesV1().CertificateSigningRequests().
		Create(context.Background(), csr, metav1.CreateOptions{})
	if err != nil {
		return "", fmt.Errorf("error creating the bootstrap CSR: %w", err)
	}

	deadline := time.Now().Add(listenTimeout)
	for time.Now().Before(deadline) {
		current, err := clientset.CertificatesV1().CertificateSigningRequests().
			Get(context.Background(), created.Name, metav1.GetOptions{})
		if err != nil {
			return "", err
		}
		for _, condition := range current.Status.Conditions {
			if condition.Type != certificatesv1.CertificateApproved {
				continue
			}
			if len(current.Status.Certificate) == 0 {
				break
			}
			block, _ := pem.Decode(current.Status.Certificate)
			if block == nil {
				return "", errors.New("the issued certificate is not PEM")
			}
			issued, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				return "", err
			}
			return issued.Subject.CommonName, nil
		}
		time.Sleep(2 * time.Second)
	}
	return "", fmt.Errorf("the cluster never approved the bootstrap CSR %s", created.Name)
}

// kubeletBootstrapCSR builds the CSR a joining kubelet creates to bootstrap
// its client certificate: CN system:node:<name>, system:nodes organization,
// the kubelet client signer and usages.
func kubeletBootstrapCSR() (*certificatesv1.CertificateSigningRequest, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	template := &x509.CertificateRequest{
		Subject: pkix.Name{
			CommonName:   "system:node:" + bootstrapNodeName,
			Organization: []string{"system:nodes"},
		},
		SignatureAlgorithm: x509.SHA256WithRSA,
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, template, key)
	if err != nil {
		return nil, err
	}
	return &certificatesv1.CertificateSigningRequest{
		ObjectMeta: metav1.ObjectMeta{
			Name: fmt.Sprintf("kboot-e2e-bootstrap-%d", time.Now().UnixNano()),
		},
		Spec: certificatesv1.CertificateSigningRequestSpec{
			Request:    pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}),
			SignerName: certificatesv1.KubeAPIServerClientKubeletSignerName,
			Usages: []certificatesv1.KeyUsage{
				certificatesv1.UsageDigitalSignature,
				certificatesv1.UsageClientAuth,
			},
		},
	}, nil
}

// bogusTokenCSRRejected verifies that a well-formed token the cluster has no
// Secret for cannot create a bootstrap CSR: the acceptance the derived token
// gets is the token's, not an open door.
func bogusTokenCSRRejected(caPEM []byte) error {
	clientset, err := bootstrapTokenClientset(caPEM, "zzzzzz.zzzzzzzzzzzzzzzz")
	if err != nil {
		return err
	}
	csr, err := kubeletBootstrapCSR()
	if err != nil {
		return err
	}
	_, err = clientset.CertificatesV1().CertificateSigningRequests().
		Create(context.Background(), csr, metav1.CreateOptions{})
	return err
}
