package test

import (
	"context"
	"os"
	"path/filepath"
	"regexp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// bootstrapTokenPattern matches a kubeadm bootstrap token in the rendered
// join configuration, capturing its ID and secret.
var bootstrapTokenPattern = regexp.MustCompile(`token: "([a-z0-9]{6})\.([a-z0-9]{16})"`)

// runKubeadmTool runs the join kubeadm command under the suite environment.
func runKubeadmTool(args []string, envOverrides ...string) toolResult {
	return runToolCmd(append([]string{"join", "kubeadm"}, args...), envOverrides...)
}

// readJoinConfig reads a generated join configuration file.
func readJoinConfig(path string) string {
	content, err := os.ReadFile(path)
	Expect(err).NotTo(HaveOccurred())
	return string(content)
}

var _ = Describe("join kubeadm", func() {
	It("derives the API server endpoint, the token and the CA cert hash from the cluster when the flags are omitted", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "kubeadm-join.compute.yaml")
		result := runKubeadmTool([]string{
			"--config-path", configPath,
			"--label-key", "node.mmontes.io/type",
			"--label-value", "compute",
		})
		Expect(result.exitCode).To(Equal(0), "stderr: %s", result.stderr)

		By("reporting the values it derived")
		Expect(result.stdout).To(ContainSubstring(
			"Derived API server endpoint from the current kubeconfig context: " + controlPlane + ":6443"))
		Expect(result.stdout).To(ContainSubstring(
			"Derived CA certificate hash from the kube-root-ca.crt ConfigMap: sha256:"))
		Expect(result.stdout).To(ContainSubstring("Created bootstrap token "))

		By("rendering the join configuration with the derived values")
		joinConfig := readJoinConfig(configPath)
		Expect(joinConfig).To(ContainSubstring("apiServerEndpoint: \"" + controlPlane + ":6443\""))
		Expect(joinConfig).To(MatchRegexp(`token: "[a-z0-9]{6}\.[a-z0-9]{16}"`))
		Expect(joinConfig).To(MatchRegexp(`- "sha256:[0-9a-f]{64}"`))

		By("creating the bootstrap token Secret the rendered token belongs to")
		match := bootstrapTokenPattern.FindStringSubmatch(joinConfig)
		Expect(match).NotTo(BeNil())
		secret, err := env.clientset.CoreV1().Secrets("kube-system").Get(
			context.Background(), "bootstrap-token-"+match[1], metav1.GetOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(secret.Data["token-secret"])).To(Equal(match[2]))
	})

	It("uses the flag values when they are provided", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "kubeadm-join.storage.yaml")
		result := runKubeadmTool([]string{
			"--config-path", configPath,
			"--api-server-endpoint", "10.0.0.20:6443",
			"--token", "abcdef.0123456789abcdef",
			"--ca-cert-hash", "sha256:deadbeef",
			"--label-key", "node.mmontes.io/type",
			"--label-value", "storage",
			"--taint", "node.mmontes.io/storage",
		})
		Expect(result.exitCode).To(Equal(0), "stderr: %s", result.stderr)
		Expect(result.stdout).NotTo(ContainSubstring("Derived "))
		Expect(result.stdout).NotTo(ContainSubstring("Created bootstrap token"))

		joinConfig := readJoinConfig(configPath)
		Expect(joinConfig).To(ContainSubstring("apiServerEndpoint: \"10.0.0.20:6443\""))
		Expect(joinConfig).To(ContainSubstring("token: \"abcdef.0123456789abcdef\""))
		Expect(joinConfig).To(ContainSubstring("- \"sha256:deadbeef\""))
	})

	It("fails when there is no kubeconfig to derive the values from", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "kubeadm-join.yaml")
		result := runKubeadmTool(
			[]string{"--config-path", configPath},
			"KUBECONFIG="+filepath.Join(GinkgoT().TempDir(), "nonexistent-kubeconfig"),
		)
		Expect(result.exitCode).To(Equal(1))
		Expect(result.stderr).To(ContainSubstring("Error: "))
	})
})
