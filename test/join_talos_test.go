package test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// extraArgs is the --kubelet-extra-args value the happy-path run uses.
	extraArgs = "--node-labels=test=test"
	// lastAppliedAnnotation is the annotation kubectl apply records.
	lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"
)

// toolResult is the outcome of one run of the command under test.
type toolResult struct {
	stdout   string
	stderr   string
	exitCode int
}

var _ = Describe("join talos", func() {
	It("copies the kubelet files to the target node and patches the ConfigMap", func() {
		By("starting from a node that has not been configured yet")
		removeRemoteKubeletFiles()

		result := runTool(joinArgs())
		Expect(result.exitCode).To(Equal(0), "stderr: %s", result.stderr)

		By("reporting its progress the way the script did")
		Expect(result.stdout).To(ContainSubstring("Using temporary directory"))
		Expect(result.stdout).To(ContainSubstring("path="))
		Expect(result.stdout).To(ContainSubstring("Copying config files to remote node"))
		Expect(result.stdout).To(ContainSubstring("target-node=" + env.targetNodeIP))
		Expect(result.stdout).To(ContainSubstring("Config files copied successfully"))
		Expect(result.stdout).To(ContainSubstring("target-node=" + env.targetNodeIP))
		Expect(result.stdout).To(ContainSubstring("Patching kubeconfig-in-cluster ConfigMap"))
		Expect(result.stdout).To(ContainSubstring("endpoint=" + controlPlane + ":6443"))
		Expect(result.stdout).To(ContainSubstring("configmap/kubeconfig-in-cluster patched"))
		Expect(result.stdout).To(ContainSubstring("ConfigMap patched successfully."))

		By("rewriting the server of the fetched kubeconfigs")
		for _, path := range []string{"/etc/kubernetes/kubelet.conf", "/etc/kubernetes/bootstrap-kubelet.conf"} {
			Expect(remoteCat(path)).To(ContainSubstring("server: https://" + controlPlane + ":6443"))
		}

		By("copying the cluster CA unchanged")
		Expect(remoteCat("/etc/kubernetes/pki/ca.crt")).To(Equal(string(kubeconfigCA())))

		By("rendering the kubelet configuration from the control-plane kubeletconfig")
		kubeletConfig := remoteCat("/var/lib/kubelet/config.yaml")
		Expect(kubeletConfig).To(ContainSubstring(`clusterDomain: "cluster.local"`))
		Expect(kubeletConfig).To(ContainSubstring("10.96.0.10"))

		By("appending the extra args to the kubelet service drop-in")
		dropIn := remoteCat("/usr/lib/systemd/system/kubelet.service.d/20-talos.conf")
		Expect(dropIn).To(ContainSubstring("ExecStart=\n"))
		Expect(dropIn).To(ContainSubstring(
			"ExecStart=/usr/bin/kubelet --bootstrap-kubeconfig=/etc/kubernetes/bootstrap-kubelet.conf"))
		Expect(dropIn).To(ContainSubstring(extraArgs))

		By("copying the files with scp-like permissions")
		Expect(remoteStat("/var/lib/kubelet/config.yaml")).To(Equal("644"))

		By("patching the kubeconfig-in-cluster ConfigMap")
		configMap := getTargetConfigMap()
		Expect(configMap.Data["kubeconfig"]).To(ContainSubstring("server: https://" + controlPlane + ":6443"))
		Expect(configMap.Data["kubeconfig"]).NotTo(ContainSubstring("127.0.0.1:7445"))
		Expect(configMap.Annotations).To(HaveKey(lastAppliedAnnotation))

		recorded := parseLastApplied(configMap.Annotations[lastAppliedAnnotation])
		Expect(recorded["apiVersion"]).To(Equal("v1"))
		Expect(recorded["kind"]).To(Equal("ConfigMap"))
		metadata, ok := recorded["metadata"].(map[string]any)
		Expect(ok).To(BeTrue())
		Expect(metadata["name"]).To(Equal(configMapName))
		Expect(metadata["namespace"]).To(Equal(configMapNS))
		data, ok := recorded["data"].(map[string]any)
		Expect(ok).To(BeTrue())
		Expect(data["kubeconfig"]).To(ContainSubstring("https://" + controlPlane + ":6443"))
		Expect(data["kubeconfig"]).NotTo(ContainSubstring("127.0.0.1:7445"))

		By("removing the temporary directory holding the kubelet credentials")
		configDir := loggedTempDir(result.stdout)
		Expect(configDir).NotTo(BeEmpty(), "stdout: %s", result.stdout)
		Expect(configDir).NotTo(BeAnExistingFile())
	})

	It("is idempotent: running it again against an already-configured node has no side effects", func() {
		first := runTool(joinArgs())
		Expect(first.exitCode).To(Equal(0), "stderr: %s", first.stderr)

		configMap := getTargetConfigMap()
		files := map[string]string{}
		for _, path := range []string{
			"/etc/kubernetes/kubelet.conf",
			"/etc/kubernetes/bootstrap-kubelet.conf",
			"/etc/kubernetes/pki/ca.crt",
			"/var/lib/kubelet/config.yaml",
			"/usr/lib/systemd/system/kubelet.service.d/20-talos.conf",
		} {
			files[path] = remoteCat(path)
		}

		second := runTool(joinArgs())
		Expect(second.exitCode).To(Equal(0), "stderr: %s", second.stderr)
		Expect(second.stdout).To(ContainSubstring("Config files already up to date"))
		Expect(second.stdout).To(ContainSubstring("configmap/kubeconfig-in-cluster already up to date"))

		rerun := getTargetConfigMap()
		Expect(rerun.ResourceVersion).To(Equal(configMap.ResourceVersion))
		Expect(rerun.Data).To(Equal(configMap.Data))
		for path, content := range files {
			Expect(remoteCat(path)).To(Equal(content))
		}
	})

	It("generates the configuration files without copying them to the target node in dry-run mode", func() {
		By("removing the kubelet files a previous run copied, to observe the dry-run skip")
		removeRemoteKubeletFiles()

		configMapBefore := getTargetConfigMap()
		result := runTool(append(joinArgs(), "--dry-run"))
		Expect(result.exitCode).To(Equal(0), "stderr: %s", result.stderr)

		By("generating the configuration files in the temporary directory")
		configDir := loggedTempDir(result.stdout)
		Expect(configDir).NotTo(BeEmpty(), "stdout: %s", result.stdout)
		for _, name := range []string{
			"kubelet.conf", "bootstrap-kubelet.conf", "ca.crt", "config.yaml", "20-talos.conf",
		} {
			Expect(filepath.Join(configDir, name)).To(BeAnExistingFile())
		}

		By("logging the dry-run mode and the skipped copy")
		Expect(result.stdout).To(ContainSubstring(
			"Dry-run mode: skipping the copy of the config files to the target node"))
		Expect(result.stdout).To(ContainSubstring("target-node=" + env.targetNodeIP))
		Expect(result.stdout).NotTo(ContainSubstring("Copying config files to remote node"))

		By("leaving the target node without the kubelet files")
		for _, path := range []string{
			"/etc/kubernetes/kubelet.conf",
			"/etc/kubernetes/bootstrap-kubelet.conf",
			"/etc/kubernetes/pki/ca.crt",
			"/var/lib/kubelet/config.yaml",
			"/usr/lib/systemd/system/kubelet.service.d/20-talos.conf",
		} {
			remoteMissing(path)
		}

		By("logging the skipped ConfigMap patch")
		Expect(result.stdout).To(ContainSubstring(
			"Dry-run mode: skipping the kubeconfig-in-cluster ConfigMap patch"))
		Expect(result.stdout).NotTo(ContainSubstring("Patching kubeconfig-in-cluster ConfigMap"))
		Expect(result.stdout).NotTo(ContainSubstring("configmap/kubeconfig-in-cluster patched"))

		By("leaving the kubeconfig-in-cluster ConfigMap untouched")
		configMapAfter := getTargetConfigMap()
		Expect(configMapAfter.ResourceVersion).To(Equal(configMapBefore.ResourceVersion))
		Expect(configMapAfter.Data).To(Equal(configMapBefore.Data))
	})

	Context("preflight failures", func() {
		It("requires --control-plane", func() {
			result := runTool([]string{"--target-node", env.targetNodeIP})
			Expect(result.exitCode).To(Equal(1))
			Expect(result.stderr).To(Equal("Error: --control-plane is required\n"))
		})

		It("requires --target-node", func() {
			result := runTool([]string{"--control-plane", controlPlane})
			Expect(result.exitCode).To(Equal(1))
			Expect(result.stderr).To(Equal("Error: --target-node is required\n"))
		})

		It("rejects a kubectl context server that does not match --control-plane", func() {
			result := runTool(joinArgs(), "KUBECONFIG="+env.kubeconfigOrig)
			Expect(result.exitCode).To(Equal(1))
			Expect(result.stderr).To(ContainSubstring("does not match --control-plane (" + controlPlane + ")"))
		})

		It("rejects a talosctl endpoint that does not match --control-plane", func() {
			result := runTool(joinArgs(), "TALOSCONFIG="+env.talosconfigOrig)
			Expect(result.exitCode).To(Equal(1))
			Expect(result.stderr).To(ContainSubstring("does not match --control-plane (" + controlPlane + ")"))
		})
	})

	Context("target node failures", func() {
		It("fails when the target node is unreachable", func() {
			result := runTool([]string{"--control-plane", controlPlane, "--target-node", env.unreachableNode})
			Expect(result.exitCode).To(Equal(1))
			Expect(result.stderr).To(ContainSubstring("Error: connecting to " + env.unreachableNode))
		})

		It("fails when the target host key is not recorded in known_hosts", func() {
			result := runTool(joinArgs(), "HOME="+freshHome(env, false))
			Expect(result.exitCode).To(Equal(1))
			Expect(result.stderr).To(ContainSubstring("host key verification failed"))
		})

		It("fails when there are no SSH credentials", func() {
			result := runTool(joinArgs(), "HOME="+freshHome(env, true))
			Expect(result.exitCode).To(Equal(1))
			Expect(result.stderr).To(ContainSubstring("no SSH credentials found"))
		})
	})

	It("fails when the kubeconfig-in-cluster ConfigMap does not exist", func() {
		DeferCleanup(func() {
			Expect(createSeedConfigMap(env)).To(Succeed())
		})
		err := env.clientset.CoreV1().ConfigMaps(configMapNS).
			Delete(context.Background(), configMapName, metav1.DeleteOptions{})
		Expect(err).NotTo(HaveOccurred())

		result := runTool(joinArgs())
		Expect(result.exitCode).To(Equal(1))
		Expect(result.stderr).To(ContainSubstring("Error: error reading kubeconfig-in-cluster ConfigMap"))
	})
})

// loggedTempDir returns the temporary directory the command logged it
// generated the configuration files in, or "" when it logged none.
func loggedTempDir(stdout string) string {
	for _, line := range splitLines(stdout) {
		if idx := strings.Index(line, `msg="Using temporary directory" path=`); idx >= 0 {
			return strings.TrimSpace(line[idx+len(`msg="Using temporary directory" path=`):])
		}
	}
	return ""
}

// freshHome creates an empty fake HOME, optionally seeded with the recorded
// host key, for the specs that exercise SSH credential failures.
func freshHome(env *testEnv, withKnownHosts bool) string {
	home := filepath.Join(GinkgoT().TempDir(), "home")
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		Fail(err.Error())
	}
	if withKnownHosts {
		knownHosts, err := os.ReadFile(filepath.Join(env.homeDir, ".ssh", "known_hosts"))
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(home, ".ssh", "known_hosts"), knownHosts, 0o644)).To(Succeed())
	}
	return home
}

// removeRemoteKubeletFiles deletes the kubelet files a previous run copied to
// the target node, so a spec starts from a node that has not been configured
// yet.
func removeRemoteKubeletFiles() {
	out, err := exec.Command("docker", "exec", env.sshdContainer, "rm", "-f",
		"/etc/kubernetes/bootstrap-kubelet.conf",
		"/etc/kubernetes/kubelet.conf",
		"/etc/kubernetes/pki/ca.crt",
		"/var/lib/kubelet/config.yaml",
		"/usr/lib/systemd/system/kubelet.service.d/20-talos.conf").CombinedOutput()
	Expect(err).NotTo(HaveOccurred(), "removing the kubelet files: %s", strings.TrimSpace(string(out)))
}

// joinArgs are the flags the happy-path run uses.
func joinArgs() []string {
	return []string{"--control-plane", controlPlane, "--target-node", env.targetNodeIP, "--kubelet-extra-args", extraArgs}
}

// runTool runs the command under test with the suite environment, the given
// command arguments and the given KEY=VALUE environment overrides.
func runTool(args []string, envOverrides ...string) toolResult {
	return runToolCmd(append([]string{"join", "talos"}, args...), envOverrides...)
}

// runToolCmd runs the kboot command with the given arguments — the subcommand
// path included — under the suite environment and the given KEY=VALUE
// environment overrides.
func runToolCmd(binArgs []string, envOverrides ...string) toolResult {
	cmd := exec.Command(env.binPath, binArgs...)
	cmd.Env = append(baseToolEnv(), envOverrides...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()

	result := toolResult{stdout: stdout.String(), stderr: stderr.String()}
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			Fail(fmt.Sprintf("running %s: %v", env.binPath, err))
		}
		result.exitCode = exitErr.ExitCode()
	}
	return result
}

// baseToolEnv is the environment the command runs with: a fake HOME holding
// the runtime-generated SSH credentials, the suite talosconfig and kubeconfig,
// and no SSH agent, so the identity files are the only credentials offered.
func baseToolEnv() []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + env.homeDir,
		"TALOSCONFIG=" + env.talosconfig,
		"KUBECONFIG=" + env.kubeconfig,
	}
}

// remoteCat reads a file from the target node container.
func remoteCat(path string) string {
	out, err := exec.Command("docker", "exec", env.sshdContainer, "cat", path).CombinedOutput()
	Expect(err).NotTo(HaveOccurred(), "reading %s on the target node: %s", path, strings.TrimSpace(string(out)))
	return string(out)
}

// remoteStat reads the permission bits of a file on the target node container.
func remoteStat(path string) string {
	out, err := exec.Command("docker", "exec", env.sshdContainer, "stat", "-c", "%a", path).CombinedOutput()
	Expect(err).NotTo(HaveOccurred(), "stat-ing %s on the target node: %s", path, strings.TrimSpace(string(out)))
	return strings.TrimSpace(string(out))
}

// remoteMissing asserts the path does not exist on the target node: the
// dry-run specs assert the copy was skipped.
func remoteMissing(path string) {
	out, err := exec.Command("docker", "exec", env.sshdContainer, "stat", path).CombinedOutput()
	Expect(err).To(HaveOccurred(), "%s exists on the target node: %s", path, strings.TrimSpace(string(out)))
}

// getTargetConfigMap reads the patched ConfigMap from the cluster.
func getTargetConfigMap() *corev1.ConfigMap {
	configMap, err := env.clientset.CoreV1().ConfigMaps(configMapNS).
		Get(context.Background(), configMapName, metav1.GetOptions{})
	Expect(err).NotTo(HaveOccurred())
	return configMap
}

// kubeconfigCA returns the certificate authority the suite kubeconfig trusts.
func kubeconfigCA() []byte {
	content, err := os.ReadFile(env.kubeconfig)
	Expect(err).NotTo(HaveOccurred())
	for _, line := range strings.Split(string(content), "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "certificate-authority-data:") {
			continue
		}
		encoded := strings.TrimSpace(strings.TrimPrefix(trimmed, "certificate-authority-data:"))
		decoded, decodeErr := base64.StdEncoding.DecodeString(encoded)
		Expect(decodeErr).NotTo(HaveOccurred())
		return decoded
	}
	Fail("the suite kubeconfig has no certificate-authority-data")
	return nil
}

// parseLastApplied unmarshals a last-applied-configuration annotation.
func parseLastApplied(annotation string) map[string]any {
	var recorded map[string]any
	Expect(json.Unmarshal([]byte(annotation), &recorded)).To(Succeed())
	return recorded
}
