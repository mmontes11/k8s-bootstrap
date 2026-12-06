// talos-config generates the kubelet configuration files an Ubuntu node needs
// to join a Talos control-plane, copies them to the target node, and patches
// the kubeconfig-in-cluster ConfigMap to use the control-plane API server.
//
// It is a drop-in replacement for the former scripts/talos-config.sh: its
// inputs are the TALOS_CONTROLPLANE, TARGET_NODE and KUBELET_EXTRA_ARGS
// environment variables, and it drives the same external CLIs (talosctl,
// kubectl, ssh, scp).
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mmontes11/k8s-bootstrap/pkg/talosconfig"
)

func main() {
	talosControlPlane := os.Getenv("TALOS_CONTROLPLANE")
	if talosControlPlane == "" {
		fmt.Fprintln(os.Stderr, "Error: TALOS_CONTROLPLANE environment variable is required.")
		os.Exit(1)
	}
	targetNode := os.Getenv("TARGET_NODE")
	if targetNode == "" {
		fmt.Fprintln(os.Stderr, "Error: TARGET_NODE environment variable is required.")
		os.Exit(1)
	}
	kubeletExtraArgs := os.Getenv("KUBELET_EXTRA_ARGS")

	// The command runs from a machine already pointed at the Talos
	// control-plane: the kubectl context and the talosctl endpoint must both
	// match it.
	currentServer := strings.TrimRight(captureOutput(
		"kubectl", "config", "view", "--minify", "-o", "jsonpath={.clusters[0].cluster.server}"), "\n")
	if currentServer != fmt.Sprintf("https://%s:6443", talosControlPlane) {
		fmt.Fprintf(os.Stderr, "Error: Current kubectl context server (%s) does not match TALOS_CONTROLPLANE (%s)\n",
			currentServer, talosControlPlane)
		os.Exit(1)
	}
	currentTalos := talosctlEndpoint()
	if currentTalos != talosControlPlane {
		fmt.Fprintf(os.Stderr, "Error: Current talosctl endpoint (%s) does not match TALOS_CONTROLPLANE (%s)\n",
			currentTalos, talosControlPlane)
		os.Exit(1)
	}

	configDir, err := os.MkdirTemp("", "")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error creating temporary directory: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Using temporary directory: %s\n", configDir)

	fetchFile(talosControlPlane, "/etc/kubernetes/kubeconfig-kubelet", filepath.Join(configDir, "kubelet.conf"))
	fetchFile(talosControlPlane, "/etc/kubernetes/bootstrap-kubeconfig", filepath.Join(configDir, "bootstrap-kubelet.conf"))
	fetchFile(talosControlPlane, "/etc/kubernetes/pki/ca.crt", filepath.Join(configDir, "ca.crt"))

	for _, name := range []string{"kubelet.conf", "bootstrap-kubelet.conf"} {
		rewriteServer(filepath.Join(configDir, name), talosControlPlane)
	}

	clusterDomain := kubeletConfigValue(talosControlPlane, "{.spec.clusterDomain}")
	clusterDNS := kubeletConfigValue(talosControlPlane, "{.spec.clusterDNS}")

	kubeletConfiguration, err := talosconfig.NewKubeletConfiguration(clusterDomain, clusterDNS)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error generating kubelet configuration: %v\n", err)
		os.Exit(1)
	}
	writeFile(filepath.Join(configDir, "config.yaml"), kubeletConfiguration)

	kubeletServiceDropIn, err := talosconfig.NewKubeletServiceDropIn(kubeletExtraArgs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error generating kubelet service drop-in: %v\n", err)
		os.Exit(1)
	}
	writeFile(filepath.Join(configDir, "20-talos.conf"), kubeletServiceDropIn)

	fmt.Printf("Copying config files to remote node: %s\n", targetNode)
	runCommand(nil, os.Stdout, "ssh", "root@"+targetNode,
		"mkdir -p /etc/kubernetes/pki /var/lib/kubelet /usr/lib/systemd/system/kubelet.service.d")
	for _, file := range []struct{ local, remote string }{
		{"bootstrap-kubelet.conf", "/etc/kubernetes/bootstrap-kubelet.conf"},
		{"kubelet.conf", "/etc/kubernetes/kubelet.conf"},
		{"ca.crt", "/etc/kubernetes/pki/ca.crt"},
		{"config.yaml", "/var/lib/kubelet/config.yaml"},
		{"20-talos.conf", "/usr/lib/systemd/system/kubelet.service.d/20-talos.conf"},
	} {
		scpFile(configDir, file.local, file.remote, targetNode)
	}
	fmt.Printf("Config files copied successfully to %s\n", targetNode)

	fmt.Printf("Patching kubeconfig-in-cluster ConfigMap to use %s:6443 ...\n", talosControlPlane)
	patchConfigMap(talosControlPlane)
	fmt.Println("ConfigMap patched successfully.")
}

// talosctlEndpoint returns the endpoint of the current talosctl configuration.
func talosctlEndpoint() string {
	var info struct {
		Endpoints []string `json:"endpoints"`
	}
	out := captureOutput("talosctl", "config", "info", "-o", "json")
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		fmt.Fprintf(os.Stderr, "Error parsing talosctl config info: %v\n", err)
		os.Exit(1)
	}
	if len(info.Endpoints) == 0 {
		return ""
	}
	return info.Endpoints[0]
}

// kubeletConfigValue reads a field from the Talos control-plane kubeletconfig.
func kubeletConfigValue(talosControlPlane, jsonPath string) string {
	out := captureOutput("talosctl", "-n", talosControlPlane, "get", "kubeletconfig", "-o", "jsonpath="+jsonPath)
	return strings.TrimRight(out, "\n")
}

// fetchFile copies a file from the Talos control-plane node to a local path.
func fetchFile(talosControlPlane, remotePath, localPath string) {
	file, err := os.Create(localPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error creating %s: %v\n", localPath, err)
		os.Exit(1)
	}
	defer file.Close()
	runCommand(nil, file, "talosctl", "-n", talosControlPlane, "cat", remotePath)
}

// rewriteServer points the kubeconfig server entry at the Talos control-plane.
func rewriteServer(path, talosControlPlane string) {
	content, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error reading %s: %v\n", path, err)
		os.Exit(1)
	}
	writeFile(path, talosconfig.RewriteServer(string(content), talosControlPlane))
}

// writeFile writes the given content to a path.
func writeFile(path, content string) {
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "Error writing %s: %v\n", path, err)
		os.Exit(1)
	}
}

// scpFile copies a generated file to the target node.
func scpFile(configDir, local, remote, targetNode string) {
	runCommand(nil, os.Stdout, "scp", filepath.Join(configDir, local),
		fmt.Sprintf("root@%s:%s", targetNode, remote))
}

// patchConfigMap replaces the in-cluster API server URL of the
// kubeconfig-in-cluster ConfigMap with the Talos control-plane API server.
func patchConfigMap(talosControlPlane string) {
	configMap := captureOutput("kubectl", "-n", "kube-system", "get", "configmap", "kubeconfig-in-cluster", "-o", "yaml")
	patched := talosconfig.RewriteConfigMapURLs(configMap, talosControlPlane)
	runCommand(strings.NewReader(patched), os.Stdout, "kubectl", "apply", "-f", "-")
}

// captureOutput runs a command and returns its standard output.
func captureOutput(name string, args ...string) string {
	var stdout bytes.Buffer
	runCommand(nil, &stdout, name, args...)
	return stdout.String()
}

// runCommand runs a command wiring its standard streams, exiting on failure.
func runCommand(stdin io.Reader, stdout io.Writer, name string, args ...string) {
	cmd := exec.Command(name, args...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error running %s %s: %v\n", name, strings.Join(args, " "), err)
		os.Exit(1)
	}
}
