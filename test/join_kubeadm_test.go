package test

import (
	"context"
	"os"
	"path/filepath"
	"regexp"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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
			"Derived API server endpoint from the current kubeconfig context"))
		Expect(result.stdout).To(ContainSubstring("endpoint=" + controlPlane + ":6443"))
		Expect(result.stdout).To(ContainSubstring(
			"Derived CA certificate hash from the kube-root-ca.crt ConfigMap"))
		Expect(result.stdout).To(ContainSubstring("ca-cert-hash=sha256:"))
		Expect(result.stdout).To(ContainSubstring("Created bootstrap token"))

		By("rendering the join configuration with the derived values")
		joinConfig := readJoinConfig(configPath)
		Expect(joinConfig).To(ContainSubstring("apiServerEndpoint: \"" + controlPlane + ":6443\""))
		Expect(joinConfig).To(MatchRegexp(`token: "[a-z0-9]{6}\.[a-z0-9]{16}"`))
		Expect(joinConfig).To(MatchRegexp(`- "sha256:[0-9a-f]{64}"`))

		By("creating the bootstrap token Secret the rendered token belongs to")
		match := bootstrapTokenPattern.FindStringSubmatch(joinConfig)
		Expect(match).NotTo(BeNil())

		By("not displaying the token over stdout")
		Expect(result.stdout).NotTo(ContainSubstring(match[1] + "." + match[2]))
		secret, err := env.clientset.CoreV1().Secrets("kube-system").Get(
			context.Background(), "bootstrap-token-"+match[1], metav1.GetOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(secret.Data["token-secret"])).To(Equal(match[2]))
		Expect(string(secret.Data["token-id"])).To(Equal(match[1]))
		Expect(string(secret.Data["auth-extra-groups"])).To(Equal(
			"system:bootstrappers:kubeadm:default-node-token"))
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

	It("copies the join configuration to the target node when --target-node and --target-path are provided", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "kubeadm-join.compute.yaml")
		targetPath := "/root/config/kubeadm-join.compute.yaml"
		result := runKubeadmTool([]string{
			"--config-path", configPath,
			"--label-key", "node.mmontes.io/type",
			"--label-value", "compute",
			"--target-node", env.targetNodeIP,
			"--target-path", targetPath,
		})
		Expect(result.exitCode).To(Equal(0), "stderr: %s", result.stderr)
		Expect(result.stdout).To(ContainSubstring("Copying join configuration to remote node"))
		Expect(result.stdout).To(ContainSubstring("target-node=" + env.targetNodeIP))
		Expect(result.stdout).To(ContainSubstring("Join configuration copied"))
		Expect(result.stdout).To(ContainSubstring("target-path=" + targetPath))

		By("placing the generated configuration on the target node, parent directories created on the way")
		Expect(remoteCat(targetPath)).To(Equal(readJoinConfig(configPath)))
		Expect(remoteStat(targetPath)).To(Equal("644"))
	})

	It("copies the configuration generated without a local file from a temporary one", func() {
		targetPath := "/root/config/kubeadm-join.no-local-file.yaml"
		result := runKubeadmTool([]string{
			"--target-node", env.targetNodeIP,
			"--target-path", targetPath,
		})
		Expect(result.exitCode).To(Equal(0), "stderr: %s", result.stderr)
		Expect(result.stdout).NotTo(ContainSubstring("Generating join configuration file"))

		joinConfig := remoteCat(targetPath)
		Expect(joinConfig).To(ContainSubstring("kind: JoinConfiguration"))
		Expect(joinConfig).To(ContainSubstring("apiServerEndpoint: \"" + controlPlane + ":6443\""))
	})

	It("generates the configuration without copying it to the target node in dry-run mode", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "kubeadm-join.dry-run.yaml")
		result := runKubeadmTool([]string{
			"--config-path", configPath,
			"--api-server-endpoint", "10.0.0.20:6443",
			"--token", "abcdef.0123456789abcdef",
			"--ca-cert-hash", "sha256:deadbeef",
			"--target-node", env.targetNodeIP,
			"--target-path", "/root/config/kubeadm-join.dry-run.yaml",
			"--dry-run",
		})
		Expect(result.exitCode).To(Equal(0), "stderr: %s", result.stderr)

		By("generating the configuration file as usual")
		joinConfig := readJoinConfig(configPath)
		Expect(joinConfig).To(ContainSubstring("kind: JoinConfiguration"))
		Expect(joinConfig).To(ContainSubstring("apiServerEndpoint: \"10.0.0.20:6443\""))

		By("logging the dry-run mode and the skipped copy")
		Expect(result.stdout).To(ContainSubstring(
			"Dry-run mode: skipping the copy of the join configuration to the target node"))
		Expect(result.stdout).To(ContainSubstring("target-node=" + env.targetNodeIP))
		Expect(result.stdout).NotTo(ContainSubstring("Copying join configuration to remote node"))

		By("leaving the target node without the configuration")
		remoteMissing("/root/config/kubeadm-join.dry-run.yaml")
	})

	It("mocks the bootstrap token without creating the Secret in dry-run mode", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "kubeadm-join.dry-run-token.yaml")
		result := runKubeadmTool([]string{
			"--config-path", configPath,
			"--api-server-endpoint", "10.0.0.20:6443",
			"--ca-cert-hash", "sha256:deadbeef",
			"--dry-run",
		})
		Expect(result.exitCode).To(Equal(0), "stderr: %s", result.stderr)

		By("generating the configuration with a locally generated token")
		joinConfig := readJoinConfig(configPath)
		match := bootstrapTokenPattern.FindStringSubmatch(joinConfig)
		Expect(match).NotTo(BeNil(), "join configuration: %s", joinConfig)

		By("logging the mocked token instead of creating one")
		Expect(result.stdout).To(ContainSubstring(
			"Dry-run mode: mocking the bootstrap token without creating the Secret in the cluster"))
		Expect(result.stdout).NotTo(ContainSubstring("Created bootstrap token"))

		By("not displaying the token over stdout")
		Expect(result.stdout).NotTo(ContainSubstring(match[1] + "." + match[2]))

		By("leaving the cluster without the bootstrap token Secret")
		_, err := env.clientset.CoreV1().Secrets("kube-system").Get(
			context.Background(), "bootstrap-token-"+match[1], metav1.GetOptions{})
		Expect(apierrors.IsNotFound(err)).To(BeTrue(), "unexpected error: %v", err)
	})

	It("fails to copy the join configuration when the target node is unreachable", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "kubeadm-join.unreachable.yaml")
		result := runKubeadmTool([]string{
			"--config-path", configPath,
			"--api-server-endpoint", "10.0.0.20:6443",
			"--token", "abcdef.0123456789abcdef",
			"--ca-cert-hash", "sha256:deadbeef",
			"--target-node", env.unreachableNode,
			"--target-path", "/root/config/kubeadm-join.yaml",
		})
		Expect(result.exitCode).To(Equal(1))
		Expect(result.stderr).To(ContainSubstring("Error: connecting to " + env.unreachableNode))
	})

	It("rejects --target-node without --target-path and --target-path without --target-node", func() {
		missingPath := runKubeadmTool([]string{
			"--config-path", filepath.Join(GinkgoT().TempDir(), "kubeadm-join.yaml"),
			"--target-node", env.targetNodeIP,
		})
		Expect(missingPath.exitCode).To(Equal(1))
		Expect(missingPath.stderr).To(ContainSubstring("--target-path is required when --target-node is provided"))

		missingNode := runKubeadmTool([]string{
			"--config-path", filepath.Join(GinkgoT().TempDir(), "kubeadm-join.yaml"),
			"--target-path", "/root/config/kubeadm-join.yaml",
		})
		Expect(missingNode.exitCode).To(Equal(1))
		Expect(missingNode.stderr).To(ContainSubstring("--target-path requires --target-node"))
	})

	It("rejects a --token that is not a bootstrap token", func() {
		result := runKubeadmTool([]string{
			"--config-path", filepath.Join(GinkgoT().TempDir(), "kubeadm-join.yaml"),
			"--api-server-endpoint", "10.0.0.20:6443",
			"--token", "not-a-bootstrap-token",
			"--ca-cert-hash", "sha256:deadbeef",
		})
		Expect(result.exitCode).To(Equal(1))
		Expect(result.stderr).To(ContainSubstring("--token must be a bootstrap token"))
	})

	It("logs timestamped progress to stdout and honors --log-level", func() {
		configPath := filepath.Join(GinkgoT().TempDir(), "kubeadm-join.log-level.yaml")
		baseFlags := []string{
			"--config-path", configPath,
			"--api-server-endpoint", "10.0.0.20:6443",
			"--token", "abcdef.0123456789abcdef",
			"--ca-cert-hash", "sha256:deadbeef",
		}

		By("timestamping the progress logs")
		result := runKubeadmTool(append(append([]string{}, baseFlags...), "--log-level", "debug"))
		Expect(result.exitCode).To(Equal(0), "stderr: %s", result.stderr)
		Expect(result.stdout).To(MatchRegexp(
			`^time=\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2}) level=INFO msg="Generating join configuration file"`))

		By("dropping the messages below the level")
		quiet := runKubeadmTool(append(append([]string{}, baseFlags...), "--log-level", "error"))
		Expect(quiet.exitCode).To(Equal(0), "stderr: %s", quiet.stderr)
		Expect(quiet.stdout).NotTo(ContainSubstring("Generating join configuration file"))

		By("failing on an unknown level")
		invalid := runKubeadmTool(append(append([]string{}, baseFlags...), "--log-level", "verbose"))
		Expect(invalid.exitCode).To(Equal(1))
		Expect(invalid.stderr).To(ContainSubstring("Error: invalid --log-level"))
	})
})
