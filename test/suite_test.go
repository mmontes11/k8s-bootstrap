// Package test runs the kboot join commands end to end against a real Talos
// control-plane cluster, an SSH/SFTP target node simulated by an Ubuntu
// container, and the kubeconfig-in-cluster ConfigMap the Talos bootstrap
// creates. The join kubeadm command's generated configuration is validated
// against the same cluster: its API server accepts the bootstrap handshake
// the command's token and CA certificate hash prepare.
//
// The suite provisions its environment with the same make targets a developer
// uses by hand — cluster-talos and node-ubuntu from make/dev.mk — overridden
// with the suite's own resource names and a temporary state directory, so the
// e2e behavior is reproducible by hand and CI runs exactly the documented
// flow. It requires Docker and make on the machine running it; the cluster
// tool (talosctl) is installed under bin/ by those targets. All credentials
// (SSH keys, Talos and Kubernetes certificates) are generated at runtime
// inside a temporary directory and removed afterwards; nothing secret is
// committed or shipped to the test environment.
package test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	// clusterName is the fixed name of the Docker Talos cluster; the -test
	// suffix keeps the suite isolated from the development environment (whose
	// cluster is named kboot-talos). The provisioning targets remove the
	// leftovers of a previous run of the same name before provisioning.
	clusterName = "kboot-test"
	// controlPlane is the address the suite publishes the Kubernetes API and
	// the Talos API on.
	controlPlane = "127.0.0.1"
	// sshNetworkName is the Docker network the container simulating the target
	// node joins: the command reaches its SSH port through the address Docker
	// assigns on that network, so the suite never publishes a host port and
	// cannot collide with an SSH daemon already listening on the machine.
	sshNetworkName = clusterName + "-ssh"
	// nodeContainerName is the container simulating the target node.
	nodeContainerName = clusterName + "-sshd"
	// listenTimeout bounds how long provisioning waits for a dependency.
	listenTimeout = 180 * time.Second
	// configMapName and configMapNS identify the ConfigMap the command patches.
	configMapName = "kubeconfig-in-cluster"
	configMapNS   = "kube-system"
	// seedKubeconfig stands for the in-cluster kubeconfig the Talos bootstrap
	// stores in the kubeconfig-in-cluster ConfigMap before the command patches
	// it: the server entry points at the loopback API proxy. The suite only
	// creates it again in the spec that deletes the ConfigMap.
	seedKubeconfig = `apiVersion: v1
clusters:
- cluster:
    certificate-authority: /var/run/secrets/kubernetes.io/serviceaccount/ca.crt
    server: https://127.0.0.1:7445
  name: local
contexts:
- context:
    cluster: local
    user: service-account
  name: local
current-context: local
kind: Config
users:
- name: service-account
  user:
    tokenFile: /var/run/secrets/kubernetes.io/serviceaccount/token
`
)

// testEnv holds the state shared by every spec of the suite.
type testEnv struct {
	workDir         string
	binPath         string
	homeDir         string
	talosconfig     string
	talosconfigOrig string
	kubeconfig      string
	kubeconfigOrig  string
	sshdContainer   string
	targetNodeIP    string
	unreachableNode string
	clientset       *kubernetes.Clientset
}

var env *testEnv

func TestJoin(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "kboot join Test Suite")
}

var _ = BeforeSuite(func() {
	var err error
	env, err = provision()
	Expect(err).NotTo(HaveOccurred(), "failed to provision the test environment")
})

var _ = AfterSuite(func() {
	if env == nil {
		return
	}
	if os.Getenv("TEST_RETAIN") == "true" {
		GinkgoWriter.Printf("retaining test environment in %s\n", env.workDir)
		return
	}
	deprovision(env)
})

// provision builds the command and provisions the Talos cluster and the Ubuntu
// target node with the development make targets, which also generate the
// credentials and the configuration files the command expects to find.
func provision() (*testEnv, error) {
	workDir, err := os.MkdirTemp("", "kboot")
	if err != nil {
		return nil, err
	}

	env := &testEnv{
		workDir:         workDir,
		binPath:         filepath.Join(workDir, "kboot"),
		homeDir:         filepath.Join(workDir, "home"),
		talosconfig:     filepath.Join(workDir, "talosconfig"),
		talosconfigOrig: filepath.Join(workDir, "talosconfig.original"),
		kubeconfig:      filepath.Join(workDir, "kubeconfig"),
		kubeconfigOrig:  filepath.Join(workDir, "kubeconfig.original"),
		sshdContainer:   nodeContainerName,
	}

	if err := buildBinary(env); err != nil {
		return nil, err
	}
	if err := runMake("cluster-talos",
		"TALOS_CLUSTER_NAME="+clusterName,
		"DEV_DIR="+workDir,
	); err != nil {
		return nil, err
	}
	if err := runMake("node-ubuntu",
		"NODE_CONTAINER_NAME="+nodeContainerName,
		"NODE_NETWORK_NAME="+sshNetworkName,
		"DEV_DIR="+workDir,
	); err != nil {
		return nil, err
	}
	if err := resolveTargetNode(env); err != nil {
		return nil, err
	}
	if err := waitForConfigMap(env); err != nil {
		return nil, err
	}
	return env, nil
}

// deprovision destroys the clusters and the node of the run with the delete
// make target and deletes the temporary directory provision created.
func deprovision(env *testEnv) {
	_ = runMake("cluster-delete",
		"TALOS_CLUSTER_NAME="+clusterName,
		"NODE_CONTAINER_NAME="+nodeContainerName,
		"NODE_NETWORK_NAME="+sshNetworkName,
		"DEV_DIR="+env.workDir,
	)
	_ = os.RemoveAll(env.workDir)
}

// repoRoot returns the repository root, the directory the make targets run in.
func repoRoot() (string, error) {
	return filepath.Abs("..")
}

// buildBinary compiles the command under test.
func buildBinary(env *testEnv) error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	cmd := exec.Command("go", "build", "-o", env.binPath, ".")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		return errWithOutput(err, out)
	}
	return nil
}

// runMake runs a make target in the repository root with the given variable
// overrides, logging its output.
func runMake(target string, overrides ...string) error {
	root, err := repoRoot()
	if err != nil {
		return err
	}
	cmd := exec.Command("make", append([]string{target}, overrides...)...)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	GinkgoWriter.Printf("make %s: %s\n", target, strings.TrimSpace(string(out)))
	if err != nil {
		return errWithOutput(err, out)
	}
	return nil
}

// resolveTargetNode reads the address the node-ubuntu target recorded for the
// target node and derives an address on the same subnet that no container
// uses, for the spec exercising an unreachable target node.
func resolveTargetNode(env *testEnv) error {
	content, err := os.ReadFile(filepath.Join(env.workDir, "node-address"))
	if err != nil {
		return err
	}
	env.targetNodeIP = strings.TrimSpace(string(content))
	if strings.Count(env.targetNodeIP, ".") != 3 {
		return fmt.Errorf("the node address file does not hold an IPv4 address: %q", env.targetNodeIP)
	}
	octets := strings.Split(env.targetNodeIP, ".")
	octets[len(octets)-1] = "99"
	env.unreachableNode = strings.Join(octets, ".")
	return nil
}

// waitForConfigMap builds the Kubernetes client of the cluster and waits for
// the Talos bootstrap to create the kubeconfig-in-cluster ConfigMap, the
// object the command patches.
func waitForConfigMap(env *testEnv) error {
	restConfig, err := clientcmd.BuildConfigFromFlags("", env.kubeconfig)
	if err != nil {
		return err
	}
	clientset, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return err
	}
	env.clientset = clientset

	deadline := time.Now().Add(listenTimeout)
	var lastErr error
	for time.Now().Before(deadline) {
		configMap, err := clientset.CoreV1().ConfigMaps(configMapNS).
			Get(context.Background(), configMapName, metav1.GetOptions{})
		if err == nil {
			if !strings.Contains(configMap.Data["kubeconfig"], "https://"+controlPlane+":7445") {
				return fmt.Errorf("the %s ConfigMap does not point at the in-cluster API proxy", configMapName)
			}
			return nil
		}
		lastErr = err
		time.Sleep(2 * time.Second)
	}
	return fmt.Errorf("the %s ConfigMap never appeared: %w", configMapName, lastErr)
}

// createSeedConfigMap creates the ConfigMap with its pre-patch content.
func createSeedConfigMap(env *testEnv) error {
	configMap := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: configMapName, Namespace: configMapNS},
		Data:       map[string]string{"kubeconfig": seedKubeconfig},
	}
	_, err := env.clientset.CoreV1().ConfigMaps(configMapNS).
		Create(context.Background(), configMap, metav1.CreateOptions{})
	return err
}

// splitLines splits a command output into non-empty trimmed lines.
func splitLines(out string) []string {
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return lines
}

// errWithOutput wraps a command error together with its combined output.
func errWithOutput(err error, out []byte) error {
	return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
}
