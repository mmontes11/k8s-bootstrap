// talos-config generates the kubelet configuration files an Ubuntu node needs
// to join a Talos control-plane, copies them to the target node, and patches
// the kubeconfig-in-cluster ConfigMap to use the control-plane API server.
//
// It is a drop-in replacement for the former scripts/talos-config.sh: its
// inputs are the TALOS_CONTROLPLANE, TARGET_NODE and KUBELET_EXTRA_ARGS
// environment variables. The Talos API, the Kubernetes API and the target node
// are reached with Go libraries (Talos machinery, client-go, x/crypto/ssh)
// instead of shelling out to talosctl, kubectl, ssh and scp.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/safe"
	"github.com/pkg/sftp"
	talosclient "github.com/siderolabs/talos/pkg/machinery/client"
	clientconfig "github.com/siderolabs/talos/pkg/machinery/client/config"
	talosk8s "github.com/siderolabs/talos/pkg/machinery/resources/k8s"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/mmontes11/k8s-bootstrap/pkg/talosconfig"
)

// lastAppliedAnnotation is the annotation kubectl apply records the applied
// object in; the ConfigMap patch keeps it in sync the same way.
const lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

func main() {
	talosControlPlane := os.Getenv("TALOS_CONTROLPLANE")
	if talosControlPlane == "" {
		fatalf("TALOS_CONTROLPLANE environment variable is required.")
	}
	targetNode := os.Getenv("TARGET_NODE")
	if targetNode == "" {
		fatalf("TARGET_NODE environment variable is required.")
	}
	kubeletExtraArgs := os.Getenv("KUBELET_EXTRA_ARGS")

	// The command runs from a machine already pointed at the Talos
	// control-plane: the kubectl context and the talosctl endpoint must both
	// match it.
	currentServer := kubeconfigServer()
	if currentServer != fmt.Sprintf("https://%s:6443", talosControlPlane) {
		fatalf("Current kubectl context server (%s) does not match TALOS_CONTROLPLANE (%s)",
			currentServer, talosControlPlane)
	}
	talosCfg, err := clientconfig.Open("")
	if err != nil {
		fatalf("%v", err)
	}
	currentTalos := talosEndpoint(talosCfg)
	if currentTalos != talosControlPlane {
		fatalf("Current talosctl endpoint (%s) does not match TALOS_CONTROLPLANE (%s)",
			currentTalos, talosControlPlane)
	}

	configDir, err := os.MkdirTemp("", "")
	if err != nil {
		fatalf("Error creating temporary directory: %v", err)
	}
	fmt.Printf("Using temporary directory: %s\n", configDir)

	talosClient, err := talosclient.New(context.Background(), talosclient.WithConfig(talosCfg))
	if err != nil {
		fatalf("Error creating Talos client: %v", err)
	}
	defer func() { _ = talosClient.Close() }()

	fetchFile(talosClient, "/etc/kubernetes/kubeconfig-kubelet", filepath.Join(configDir, "kubelet.conf"))
	fetchFile(talosClient, "/etc/kubernetes/bootstrap-kubeconfig", filepath.Join(configDir, "bootstrap-kubelet.conf"))
	fetchFile(talosClient, "/etc/kubernetes/pki/ca.crt", filepath.Join(configDir, "ca.crt"))

	for _, name := range []string{"kubelet.conf", "bootstrap-kubelet.conf"} {
		rewriteServer(filepath.Join(configDir, name), talosControlPlane)
	}

	clusterDomain, clusterDNS := kubeletConfig(talosClient)

	kubeletConfiguration, err := talosconfig.NewKubeletConfiguration(clusterDomain, clusterDNS)
	if err != nil {
		fatalf("Error generating kubelet configuration: %v", err)
	}
	writeFile(filepath.Join(configDir, "config.yaml"), kubeletConfiguration)

	kubeletServiceDropIn, err := talosconfig.NewKubeletServiceDropIn(kubeletExtraArgs)
	if err != nil {
		fatalf("Error generating kubelet service drop-in: %v", err)
	}
	writeFile(filepath.Join(configDir, "20-talos.conf"), kubeletServiceDropIn)

	copyToNode(configDir, targetNode)

	fmt.Printf("Patching kubeconfig-in-cluster ConfigMap to use %s:6443 ...\n", talosControlPlane)
	patchConfigMap(talosControlPlane)
	fmt.Println("ConfigMap patched successfully.")
}

// fatalf prints the error and exits, the way the script's set -e did.
func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "Error: "+format+"\n", args...)
	os.Exit(1)
}

// kubeconfigServer returns the API server of the current kubectl context, the
// same value kubectl config view --minify reports.
func kubeconfigServer() string {
	clientConfig := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(),
		&clientcmd.ConfigOverrides{},
	)
	rawConfig, err := clientConfig.RawConfig()
	if err != nil {
		fatalf("Error reading kubeconfig: %v", err)
	}
	kubectlContext, ok := rawConfig.Contexts[rawConfig.CurrentContext]
	if !ok {
		return ""
	}
	cluster, ok := rawConfig.Clusters[kubectlContext.Cluster]
	if !ok {
		return ""
	}
	return cluster.Server
}

// talosEndpoint returns the endpoint of the current talosctl configuration
// context, the same value talosctl config info reports.
func talosEndpoint(cfg *clientconfig.Config) string {
	if cfg.Context == "" {
		fatalf("no talosctl context is set")
	}
	talosContext, ok := cfg.Contexts[cfg.Context]
	if !ok {
		fatalf("talosctl context %q not found", cfg.Context)
	}
	if len(talosContext.Endpoints) == 0 {
		return ""
	}
	return talosContext.Endpoints[0]
}

// fetchFile copies a file from the Talos control-plane node to a local path.
func fetchFile(talosClient *talosclient.Client, remotePath, localPath string) {
	file, err := os.Create(localPath)
	if err != nil {
		fatalf("Error creating %s: %v", localPath, err)
	}
	defer func() { _ = file.Close() }()

	stream, err := talosClient.Read(context.Background(), remotePath)
	if err != nil {
		fatalf("Error reading %s from control plane: %v", remotePath, err)
	}
	defer func() { _ = stream.Close() }()

	if _, err := io.Copy(file, stream); err != nil {
		fatalf("Error reading %s from control plane: %v", remotePath, err)
	}
}

// rewriteServer points the kubeconfig server entry at the Talos control-plane.
func rewriteServer(path, talosControlPlane string) {
	content, err := os.ReadFile(path)
	if err != nil {
		fatalf("Error reading %s: %v", path, err)
	}
	writeFile(path, talosconfig.RewriteServer(string(content), talosControlPlane))
}

// writeFile writes the given content to a path.
func writeFile(path, content string) {
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		fatalf("Error writing %s: %v", path, err)
	}
}

// kubeletConfig reads the cluster domain and DNS servers from the Talos
// control-plane kubeletconfig.
func kubeletConfig(talosClient *talosclient.Client) (string, []string) {
	metadata := resource.NewMetadata(talosk8s.NamespaceName, talosk8s.KubeletConfigType,
		talosk8s.KubeletID, resource.VersionUndefined)
	kubeletConfig, err := safe.StateGet[*talosk8s.KubeletConfig](context.Background(), talosClient.COSI, metadata)
	if err != nil {
		fatalf("Error reading kubeletconfig from control plane: %v", err)
	}
	return kubeletConfig.TypedSpec().ClusterDomain, kubeletConfig.TypedSpec().ClusterDNS
}

// copyToNode creates the kubelet directories on the target node and copies the
// generated files to them over SSH.
func copyToNode(configDir, targetNode string) {
	fmt.Printf("Copying config files to remote node: %s\n", targetNode)

	sshClient, err := dialSSH(targetNode)
	if err != nil {
		fatalf("Error connecting to %s: %v", targetNode, err)
	}
	defer func() { _ = sshClient.Close() }()

	session, err := sshClient.NewSession()
	if err != nil {
		fatalf("Error opening session to %s: %v", targetNode, err)
	}
	output, err := session.CombinedOutput("mkdir -p /etc/kubernetes/pki /var/lib/kubelet /usr/lib/systemd/system/kubelet.service.d")
	if err != nil {
		fatalf("Error creating directories on %s: %v: %s", targetNode, err, strings.TrimSpace(string(output)))
	}
	// The command already ran and the remote may have closed the channel, so
	// closing the session is best-effort cleanup.
	_ = session.Close()

	sftpClient, err := sftp.NewClient(sshClient)
	if err != nil {
		fatalf("Error opening SFTP connection to %s: %v", targetNode, err)
	}
	defer func() { _ = sftpClient.Close() }()

	for _, file := range []struct{ local, remote string }{
		{"bootstrap-kubelet.conf", "/etc/kubernetes/bootstrap-kubelet.conf"},
		{"kubelet.conf", "/etc/kubernetes/kubelet.conf"},
		{"ca.crt", "/etc/kubernetes/pki/ca.crt"},
		{"config.yaml", "/var/lib/kubelet/config.yaml"},
		{"20-talos.conf", "/usr/lib/systemd/system/kubelet.service.d/20-talos.conf"},
	} {
		uploadFile(sftpClient, filepath.Join(configDir, file.local), file.remote)
	}

	fmt.Printf("Config files copied successfully to %s\n", targetNode)
}

// dialSSH connects to the target node as root, verifying its host key against
// ~/.ssh/known_hosts and authenticating with the SSH agent or the default
// identity files.
func dialSSH(targetNode string) (*ssh.Client, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	knownHosts, err := knownhosts.New(filepath.Join(home, ".ssh", "known_hosts"))
	if err != nil {
		return nil, fmt.Errorf("host key verification failed: %w (connect to the node once with ssh to record its host key)", err)
	}

	authMethods, cleanup, err := sshAuthMethods(home)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	return ssh.Dial("tcp", net.JoinHostPort(targetNode, "22"), &ssh.ClientConfig{
		User:            "root",
		HostKeyCallback: knownHosts,
		// Prefer the host key algorithms in the order OpenSSH does, so the
		// key OpenSSH recorded in known_hosts is the one verified.
		HostKeyAlgorithms: []string{
			ssh.KeyAlgoED25519,
			ssh.KeyAlgoECDSA256,
			ssh.KeyAlgoECDSA384,
			ssh.KeyAlgoECDSA521,
			ssh.KeyAlgoRSASHA256,
			ssh.KeyAlgoRSASHA512,
		},
		Auth: authMethods,
	})
}

// sshAuthMethods collects the SSH public key signers: the ones offered by the
// SSH agent, plus the default identity files. cleanup releases the agent
// connection once authentication is done.
func sshAuthMethods(home string) (methods []ssh.AuthMethod, cleanup func(), err error) {
	cleanup = func() {}

	var signers []ssh.Signer

	if sshAuthSocket := os.Getenv("SSH_AUTH_SOCK"); sshAuthSocket != "" {
		agentConn, dialErr := net.Dial("unix", sshAuthSocket)
		if dialErr != nil {
			return nil, cleanup, dialErr
		}
		agentSigners, listErr := agent.NewClient(agentConn).Signers()
		if listErr != nil {
			_ = agentConn.Close()
			return nil, cleanup, listErr
		}
		signers = append(signers, agentSigners...)
		cleanup = func() { _ = agentConn.Close() }
	}

	for _, name := range []string{"id_rsa", "id_ed25519", "id_ecdsa"} {
		key, readErr := os.ReadFile(filepath.Join(home, ".ssh", name))
		if readErr != nil {
			continue
		}
		signer, parseErr := ssh.ParsePrivateKey(key)
		if parseErr != nil {
			continue
		}
		signers = append(signers, signer)
	}

	if len(signers) == 0 {
		return nil, cleanup, errors.New("no SSH credentials found: load a key into the SSH agent or add ~/.ssh/id_rsa, id_ed25519 or id_ecdsa")
	}

	return []ssh.AuthMethod{ssh.PublicKeys(signers...)}, cleanup, nil
}

// uploadFile copies a local file to the target node over SFTP, giving it the
// same permissions scp would.
func uploadFile(sftpClient *sftp.Client, local, remote string) {
	source, err := os.Open(local)
	if err != nil {
		fatalf("Error opening %s: %v", local, err)
	}
	defer func() { _ = source.Close() }()

	destination, err := sftpClient.OpenFile(remote, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		fatalf("Error uploading %s to %s: %v", local, remote, err)
	}

	if _, err := io.Copy(destination, source); err != nil {
		fatalf("Error uploading %s to %s: %v", local, remote, err)
	}
	if err := destination.Close(); err != nil {
		fatalf("Error uploading %s to %s: %v", local, remote, err)
	}
	if err := sftpClient.Chmod(remote, 0o644); err != nil {
		fatalf("Error uploading %s to %s: %v", local, remote, err)
	}
}

// patchConfigMap replaces the in-cluster API server URL of the
// kubeconfig-in-cluster ConfigMap with the Talos control-plane API server.
func patchConfigMap(talosControlPlane string) {
	clientConfig := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(),
		&clientcmd.ConfigOverrides{},
	)
	restConfig, err := clientConfig.ClientConfig()
	if err != nil {
		fatalf("Error loading kubeconfig: %v", err)
	}
	clientset, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		fatalf("Error creating Kubernetes client: %v", err)
	}

	configMaps := clientset.CoreV1().ConfigMaps("kube-system")
	configMap, err := configMaps.Get(context.Background(), "kubeconfig-in-cluster", metav1.GetOptions{})
	if err != nil {
		fatalf("Error reading kubeconfig-in-cluster ConfigMap: %v", err)
	}

	configMap.Data = talosconfig.RewriteConfigMapURLs(configMap.Data, talosControlPlane)
	setLastAppliedAnnotation(configMap)

	if _, err := configMaps.Update(context.Background(), configMap, metav1.UpdateOptions{}); err != nil {
		fatalf("Error updating kubeconfig-in-cluster ConfigMap: %v", err)
	}
	fmt.Println("configmap/kubeconfig-in-cluster patched")
}

// setLastAppliedAnnotation records the ConfigMap as applied, the way kubectl
// apply does, so a later apply of the object does not resurrect the old
// in-cluster API server URL. The recorded object matches what the former
// `kubectl get -o yaml | kubectl apply -f -` pipeline recorded: TypeMeta set,
// no managedFields (kubectl get hides them), and an empty annotations map when
// the object has no annotations of its own.
func setLastAppliedAnnotation(configMap *corev1.ConfigMap) {
	record := configMap.DeepCopy()
	record.TypeMeta = metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"}
	record.ManagedFields = nil
	delete(record.Annotations, lastAppliedAnnotation)

	recorded, err := runtime.DefaultUnstructuredConverter.ToUnstructured(record)
	if err != nil {
		fatalf("Error recording last applied configuration: %v", err)
	}
	stringifyResourceVersion(recorded)

	metadata, ok := recorded["metadata"].(map[string]any)
	if ok {
		if _, exists := metadata["annotations"]; !exists {
			metadata["annotations"] = map[string]any{}
		}
	}

	annotation, err := json.Marshal(recorded)
	if err != nil {
		fatalf("Error recording last applied configuration: %v", err)
	}

	if configMap.Annotations == nil {
		configMap.Annotations = map[string]string{}
	}
	configMap.Annotations[lastAppliedAnnotation] = string(annotation)
}

// stringifyResourceVersion converts the resourceVersion number of the
// unstructured conversion into the string form kubectl records in the
// last-applied-configuration annotation.
func stringifyResourceVersion(recorded map[string]any) {
	metadata, ok := recorded["metadata"].(map[string]any)
	if !ok {
		return
	}
	if resourceVersion, ok := metadata["resourceVersion"].(int64); ok {
		metadata["resourceVersion"] = strconv.FormatInt(resourceVersion, 10)
	}
}
