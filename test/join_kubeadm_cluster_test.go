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
	"os/exec"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	certificatesv1 "k8s.io/api/certificates/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	// kubeadmClusterName is the name of the kind cluster the generated join
	// configuration is validated against: kind provisions its control plane
	// with kubeadm, the tool under test.
	kubeadmClusterName = "kboot-kubeadm-test"
	// kindNodeImage pins the Kubernetes version of that cluster.
	kindNodeImage = "kindest/node:v1.37.0"
	// bootstrapNodeName is the node identity of the bootstrap CSR the spec
	// creates with the derived token, the handshake a joining kubelet runs.
	bootstrapNodeName = "kboot-e2e-node"
)

var (
	// apiServerEndpointPattern matches the endpoint of a join configuration.
	apiServerEndpointPattern = regexp.MustCompile(`apiServerEndpoint: "([^"]+)"`)

	// kindOnce provisions the kind cluster the first spec that needs it runs,
	// so the rest of the suite never pays for it and a provisioning failure
	// fails only that spec.
	kindOnce         sync.Once
	kindKubeconfig   string
	kindProvisionErr error
)

var _ = Describe("join kubeadm against a kubeadm cluster", func() {
	It("generates a join configuration the cluster accepts", func() {
		kindOnce.Do(func() {
			kindKubeconfig, kindProvisionErr = provisionKindCluster()
		})
		Expect(kindProvisionErr).NotTo(HaveOccurred(), "failed to provision the kind cluster")

		By("generating the join configuration against the kind cluster")
		configPath := filepath.Join(GinkgoT().TempDir(), "kubeadm-join.yaml")
		result := runKubeadmTool([]string{
			"--config-path", configPath,
		}, "KUBECONFIG="+kindKubeconfig)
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

// provisionKindCluster creates the kind cluster the acceptance spec runs
// against and returns the path of its admin kubeconfig.
func provisionKindCluster() (string, error) {
	if err := requireKind(); err != nil {
		return "", err
	}
	kubeconfig := filepath.Join(env.workDir, "kind-kubeconfig")
	cmd := exec.Command("kind", "create", "cluster",
		"--name", kubeadmClusterName,
		"--image", kindNodeImage,
		"--kubeconfig", kubeconfig,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", errWithOutput(err, out)
	}
	if err := waitForClusterCA(kubeconfig); err != nil {
		return "", err
	}
	return kubeconfig, nil
}

// waitForClusterCA blocks until the kind cluster's RootCACertPublisher
// publishes the kube-root-ca.crt ConfigMap the command derives the discovery
// hash from: it appears a few seconds after the cluster is up.
func waitForClusterCA(kubeconfig string) error {
	restConfig, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		return err
	}
	clientset, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(listenTimeout)
	for time.Now().Before(deadline) {
		_, err := clientset.CoreV1().ConfigMaps("kube-system").Get(
			context.Background(), "kube-root-ca.crt", metav1.GetOptions{})
		if err == nil {
			return nil
		}
		time.Sleep(2 * time.Second)
	}
	return errors.New("the kube-root-ca.crt ConfigMap never appeared in the kind cluster")
}

// requireKind fails early with an actionable message when kind is missing
// from the machine running the suite.
func requireKind() error {
	if out, err := exec.Command("kind", "version").CombinedOutput(); err != nil {
		return errWithOutput(err, out)
	}
	return nil
}

// kindClientset builds the admin client of the kind cluster from its kubeconfig.
func kindClientset() *kubernetes.Clientset {
	restConfig, err := clientcmd.BuildConfigFromFlags("", kindKubeconfig)
	Expect(err).NotTo(HaveOccurred())
	clientset, err := kubernetes.NewForConfig(restConfig)
	Expect(err).NotTo(HaveOccurred())
	return clientset
}

// clusterCACertPEM returns the cluster CA certificate, the one the command
// hashes into the join configuration's caCertHashes.
func clusterCACertPEM() []byte {
	configMap, err := kindClientset().CoreV1().ConfigMaps("kube-system").Get(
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
// bootstrap token only: the kind kubeconfig's client certificate would
// otherwise take precedence over the bearer token.
func bootstrapTokenClientset(caPEM []byte, token string) (*kubernetes.Clientset, error) {
	restConfig, err := clientcmd.BuildConfigFromFlags("", kindKubeconfig)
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
// gets is the token's, not an open door. The kind cluster cannot use
// abcdef.0123456789abcdef for this: kind's kubeadm init creates that exact
// token to join its workers.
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
