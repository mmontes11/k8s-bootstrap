// Package test runs the kboot join commands end to end against a real Talos
// control-plane cluster provisioned with Docker, an SSH/SFTP target node
// simulated by a container attached to a dedicated Docker network, and the
// kubeconfig-in-cluster ConfigMap the Talos bootstrap creates. The join
// kubeadm command's generated configuration is additionally validated against
// a real kubeadm cluster provisioned with kind.
//
// The suite requires Docker, talosctl and kind on the machine running it. All
// credentials (SSH keys, Talos and Kubernetes certificates) are generated at
// runtime inside a temporary directory and removed afterwards; nothing
// secret is committed or shipped to the test environment.
package test

import (
	"context"
	"errors"
	"fmt"
	"net"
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
	"sigs.k8s.io/yaml"
)

const (
	// clusterName is the fixed name of the Docker Talos cluster; a pre-clean
	// step removes leftovers of previous runs before provisioning.
	clusterName = "talos-config-test"
	// controlPlane is the address the suite publishes the Kubernetes API and
	// the Talos API on.
	controlPlane = "127.0.0.1"
	// sshNetworkName is the Docker network the container simulating the target
	// node joins: the command reaches its SSH port through the address Docker
	// assigns on that network, so the suite never publishes a host port and
	// cannot collide with an SSH daemon already listening on the machine.
	sshNetworkName = clusterName + "-ssh"
	// alpineImage is the base image of the containers simulating the target
	// node and generating the test SSH keys.
	alpineImage = "alpine:3.20"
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

// provision builds the command, creates the Talos cluster and the SSH target
// node, and prepares the credentials and configuration files the command
// expects to find.
func provision() (*testEnv, error) {
	workDir, err := os.MkdirTemp("", "talos-config-test")
	if err != nil {
		return nil, err
	}

	env := &testEnv{
		workDir:         workDir,
		binPath:         filepath.Join(workDir, "kboot"),
		homeDir:         filepath.Join(workDir, "home"),
		talosconfig:     filepath.Join(workDir, "talosconfig"),
		talosconfigOrig: filepath.Join(workDir, "talosconfig-original"),
		kubeconfig:      filepath.Join(workDir, "kubeconfig"),
		kubeconfigOrig:  filepath.Join(workDir, "kubeconfig-original"),
		sshdContainer:   clusterName + "-sshd",
	}

	if err := cleanLeftovers(); err != nil {
		return nil, err
	}
	if err := buildBinary(env); err != nil {
		return nil, err
	}
	if err := createCluster(env); err != nil {
		return nil, err
	}
	if err := prepareKubeconfig(env); err != nil {
		return nil, err
	}
	if err := prepareTalosconfig(env); err != nil {
		return nil, err
	}
	if err := waitForConfigMap(env); err != nil {
		return nil, err
	}
	if err := prepareTargetNode(env); err != nil {
		return nil, err
	}
	return env, nil
}

// deprovision removes the containers and networks of the run, destroys the
// cluster and deletes the temporary directory created by provision.
func deprovision(env *testEnv) {
	runQuiet("docker", "rm", "-f", env.sshdContainer)
	runQuiet("docker", "network", "rm", sshNetworkName)
	runQuiet("talosctl", "cluster", "destroy", "--name", clusterName)
	runQuiet("kind", "delete", "cluster", "--name", kubeadmClusterName)
	_ = os.RemoveAll(env.workDir)
}

// cleanLeftovers removes the cluster, containers, networks and state of a
// previous run, if any, so the suite can provision a fresh environment.
func cleanLeftovers() error {
	runQuiet("talosctl", "cluster", "destroy", "--name", clusterName)
	runQuiet("kind", "delete", "cluster", "--name", kubeadmClusterName)
	out, err := exec.Command("docker", "ps", "-aq", "--filter", "name="+clusterName).Output()
	if err != nil {
		return err
	}
	for _, id := range splitLines(string(out)) {
		_ = exec.Command("docker", "rm", "-f", id).Run()
	}
	runQuiet("docker", "network", "rm", sshNetworkName)
	runQuiet("docker", "network", "rm", clusterName)
	if home, homeErr := os.UserHomeDir(); homeErr == nil {
		_ = os.RemoveAll(filepath.Join(home, ".talos", "clusters", clusterName))
	}
	return nil
}

// buildBinary compiles the command under test.
func buildBinary(env *testEnv) error {
	repoRoot, err := filepath.Abs("..")
	if err != nil {
		return err
	}
	cmd := exec.Command("go", "build", "-o", env.binPath, "./cmd/kboot")
	cmd.Dir = repoRoot
	out, err := cmd.CombinedOutput()
	if err != nil {
		return errWithOutput(err, out)
	}
	return nil
}

// createCluster creates a Docker Talos cluster with a single control-plane
// node, publishing the Kubernetes API and the Talos API on fixed host ports
// so the command can reach them as 127.0.0.1.
func createCluster(env *testEnv) error {
	if err := requireTalosctl(); err != nil {
		return err
	}
	cmd := exec.Command("talosctl", "cluster", "create", "docker",
		"--name", clusterName,
		"--workers", "0",
		"--exposed-ports", "6443:6443/tcp,50000:50000/tcp",
		"--talosconfig-destination", env.talosconfig,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return errWithOutput(err, out)
	}
	return waitForPorts()
}

// requireTalosctl fails early with an actionable message when talosctl is
// missing from the machine running the suite.
func requireTalosctl() error {
	cmd := exec.Command("talosctl", "version", "--client", "--short")
	if out, err := cmd.CombinedOutput(); err != nil {
		return errWithOutput(err, out)
	}
	return nil
}

// waitForPorts blocks until the published Kubernetes and Talos API ports
// accept connections.
func waitForPorts() error {
	for _, port := range []string{"6443", "50000"} {
		if err := waitForPort(port); err != nil {
			return err
		}
	}
	return nil
}

// waitForPort blocks until the given host port accepts connections.
func waitForPort(port string) error {
	address := controlPlane + ":" + port
	deadline := time.Now().Add(listenTimeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", address, 2*time.Second)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		time.Sleep(2 * time.Second)
	}
	return fmt.Errorf("port %s did not open within %s", port, listenTimeout)
}

// prepareKubeconfig downloads the admin kubeconfig of the cluster, keeps a
// copy of it as generated by talosctl, and rewrites its server entry to the
// published Kubernetes API port.
func prepareKubeconfig(env *testEnv) error {
	cmd := exec.Command("talosctl", "--talosconfig", env.talosconfig,
		"kubeconfig", env.kubeconfig, "--merge=false", "--nodes", controlPlane)
	if out, err := cmd.CombinedOutput(); err != nil {
		return errWithOutput(err, out)
	}
	original, err := os.ReadFile(env.kubeconfig)
	if err != nil {
		return err
	}
	if err := os.WriteFile(env.kubeconfigOrig, original, 0o600); err != nil {
		return err
	}
	rewritten, err := rewriteServerLines(string(original), "https://"+controlPlane+":6443")
	if err != nil {
		return err
	}
	return os.WriteFile(env.kubeconfig, []byte(rewritten), 0o600)
}

// prepareTalosconfig keeps a copy of the talosconfig as generated by
// talosctl and rewrites its endpoint to the bare control-plane address, the
// value the command compares TALOS_CONTROLPLANE against.
func prepareTalosconfig(env *testEnv) error {
	original, err := os.ReadFile(env.talosconfig)
	if err != nil {
		return err
	}
	if err := os.WriteFile(env.talosconfigOrig, original, 0o600); err != nil {
		return err
	}
	var cfg map[string]any
	if err := yaml.Unmarshal(original, &cfg); err != nil {
		return err
	}
	contexts, ok := cfg["contexts"].(map[string]any)
	if !ok {
		return errors.New("talosconfig has no contexts")
	}
	contextName, ok := cfg["context"].(string)
	if !ok {
		return errors.New("talosconfig has no current context")
	}
	context, ok := contexts[contextName].(map[string]any)
	if !ok {
		return errors.New("talosconfig current context not found")
	}
	context["endpoints"] = []any{controlPlane}
	rewritten, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(env.talosconfig, rewritten, 0o600)
}

// seedConfigMap builds the Kubernetes client of the cluster and waits for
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

// prepareTargetNode generates the SSH credentials at runtime and starts the
// container simulating the target node: an OpenSSH server whose host key is
// recorded in the fake HOME known_hosts and whose authorized_keys holds the
// generated client key. The private host key never leaves the container.
func prepareTargetNode(env *testEnv) error {
	if err := os.MkdirAll(filepath.Join(env.homeDir, ".ssh"), 0o700); err != nil {
		return err
	}
	if err := generateClientKey(env); err != nil {
		return err
	}
	if err := startSSHD(env); err != nil {
		return err
	}
	if err := resolveTargetNodeIP(env); err != nil {
		return err
	}
	if err := recordHostKey(env); err != nil {
		return err
	}
	if err := authorizeClientKey(env); err != nil {
		return err
	}
	return waitForSSHListen(env)
}

// generateClientKey creates an ed25519 keypair in a throwaway container and
// copies it out: the private key becomes the SSH identity of the fake HOME,
// the public key is pushed to the target node afterwards.
func generateClientKey(env *testEnv) error {
	keygen := clusterName + "-keygen"
	script := `apk add --no-cache openssh-keygen >/dev/null 2>&1; ` +
		`ssh-keygen -q -t ed25519 -f /tmp/id_ed25519 -N "" -C talos-config-test`
	cmd := exec.Command("docker", "run", "--name", keygen, alpineImage, "sh", "-c", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = exec.Command("docker", "rm", "-f", keygen).Run()
		return errWithOutput(err, out)
	}
	privateKey := filepath.Join(env.homeDir, ".ssh", "id_ed25519")
	publicKey := filepath.Join(env.workDir, "client.pub")
	if err := dockerCopy(keygen, "/tmp/id_ed25519", privateKey); err != nil {
		return err
	}
	if err := dockerCopy(keygen, "/tmp/id_ed25519.pub", publicKey); err != nil {
		return err
	}
	_ = exec.Command("docker", "rm", keygen).Run()
	return os.Chmod(privateKey, 0o600)
}

// startSSHD starts the container simulating the target node on a dedicated
// Docker network, without publishing any host port: the command reaches its
// SSH port through the address Docker assigns on that network. It installs
// OpenSSH with the SFTP subsystem, generates its host key inside the
// container and runs sshd in the foreground.
func startSSHD(env *testEnv) error {
	if out, err := exec.Command("docker", "network", "create", sshNetworkName).CombinedOutput(); err != nil {
		return errWithOutput(err, out)
	}
	script := `set -e; ` +
		`apk add --no-cache openssh-server openssh-sftp-server >/dev/null; ` +
		`install -d -m 755 -o root -g root /var/empty; ` +
		`ssh-keygen -q -t ed25519 -f /etc/ssh/host_ed25519 -N ""; ` +
		`mkdir -p /root/.ssh; ` +
		`chmod 755 /root; ` +
		`chmod 700 /root/.ssh; ` +
		`exec /usr/sbin/sshd -D -e -h /etc/ssh/host_ed25519`
	cmd := exec.Command("docker", "run", "-d", "--name", env.sshdContainer,
		"--network", sshNetworkName, alpineImage, "sh", "-c", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		return errWithOutput(err, out)
	}
	return nil
}

// resolveTargetNodeIP reads the address Docker assigned the target node
// container on its network — the address the command connects to — and derives
// an address on the same subnet that no container uses, for the spec
// exercising an unreachable target node.
func resolveTargetNodeIP(env *testEnv) error {
	out, err := exec.Command("docker", "inspect", "-f",
		"{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}", env.sshdContainer).CombinedOutput()
	if err != nil {
		return errWithOutput(err, out)
	}
	addresses := splitLines(string(out))
	if len(addresses) == 0 || strings.Count(addresses[0], ".") != 3 {
		return fmt.Errorf("no IPv4 address found for container %s", env.sshdContainer)
	}
	env.targetNodeIP = addresses[0]
	octets := strings.Split(env.targetNodeIP, ".")
	octets[len(octets)-1] = "99"
	env.unreachableNode = strings.Join(octets, ".")
	return nil
}

// recordHostKey copies the host key the container generated into the fake
// HOME known_hosts, the way recording it with ssh-keyscan would.
func recordHostKey(env *testEnv) error {
	hostKey, err := copyFromContainer(env, "/etc/ssh/host_ed25519.pub")
	if err != nil {
		return err
	}
	line := strings.TrimSpace(string(hostKey))
	if line == "" {
		return errors.New("empty host key copied from the target node")
	}
	knownHosts := filepath.Join(env.homeDir, ".ssh", "known_hosts")
	return os.WriteFile(knownHosts, []byte(env.targetNodeIP+" "+line+"\n"), 0o644)
}

// authorizeClientKey pushes the generated client public key into the target
// node authorized_keys, the way ssh-copy-id would.
func authorizeClientKey(env *testEnv) error {
	publicKey, err := os.ReadFile(filepath.Join(env.workDir, "client.pub"))
	if err != nil {
		return err
	}
	cmd := exec.Command("docker", "exec", "-i", env.sshdContainer, "sh", "-c",
		"cat > /root/.ssh/authorized_keys; chmod 600 /root/.ssh/authorized_keys")
	cmd.Stdin = strings.NewReader(string(publicKey))
	if out, err := cmd.CombinedOutput(); err != nil {
		return errWithOutput(err, out)
	}
	return nil
}

// waitForSSHListen blocks until the target node sshd listens on port 22.
func waitForSSHListen(env *testEnv) error {
	deadline := time.Now().Add(listenTimeout)
	for time.Now().Before(deadline) {
		out, err := exec.Command("docker", "exec", env.sshdContainer,
			"netstat", "-tnal").CombinedOutput()
		if err == nil && strings.Contains(string(out), ":22 ") {
			return nil
		}
		time.Sleep(time.Second)
	}
	return errors.New("target node sshd did not start listening on port 22")
}

// rewriteServerLines points every server entry of a kubeconfig at the given
// API server, keeping the indentation of the original lines.
func rewriteServerLines(content, server string) (string, error) {
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if !strings.Contains(line, "server:") {
			continue
		}
		lines[i] = line[:strings.Index(line, ":")] + ": " + server
	}
	return strings.Join(lines, "\n"), nil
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

// dockerCopy copies a file out of a container to a local path.
func dockerCopy(container, remotePath, localPath string) error {
	cmd := exec.Command("docker", "cp", container+":"+remotePath, localPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return errWithOutput(err, out)
	}
	return nil
}

// copyFromContainer retries copying a file out of a container until it can be
// read, and returns its content.
func copyFromContainer(env *testEnv, remotePath string) ([]byte, error) {
	tmp, err := os.CreateTemp(env.workDir, "copy")
	if err != nil {
		return nil, err
	}
	tmpName := tmp.Name()
	_ = tmp.Close()
	defer func() { _ = os.Remove(tmpName) }()

	deadline := time.Now().Add(listenTimeout)
	for time.Now().Before(deadline) {
		if err := dockerCopy(env.sshdContainer, remotePath, tmpName); err == nil {
			return os.ReadFile(tmpName)
		}
		time.Sleep(time.Second)
	}
	return nil, fmt.Errorf("file %s never became readable in container %s", remotePath, env.sshdContainer)
}

// runQuiet executes a command for best-effort cleanup, logging its output.
func runQuiet(name string, args ...string) {
	out, _ := exec.Command(name, args...).CombinedOutput()
	GinkgoWriter.Printf("%s %s: %s\n", name, strings.Join(args, " "), strings.TrimSpace(string(out)))
}
