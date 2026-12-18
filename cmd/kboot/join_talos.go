// The join talos command generates the kubelet configuration files an Ubuntu
// node needs to join a Talos control-plane, copies them to the target node, and
// patches the kubeconfig-in-cluster ConfigMap to use the control-plane API
// server.
//
// Its inputs are the --control-plane, --target-node and --kubelet-extra-args
// flags. The Talos API and the Kubernetes API are reached with Go libraries
// (Talos machinery, client-go) and the target node with the shared SSH/SFTP
// utilities in pkg/remotecopy, instead of shelling out to talosctl, kubectl,
// ssh and scp. The former scripts/talos-config.sh comes back deprecated but
// standalone — it does not delegate to this command.
//
// Running it against an already-configured node is idempotent: the files
// already in place are not copied again and the ConfigMap patch is skipped.
//
// The temporary directory holding the generated files — including the
// kubelet client credentials — is removed once a real run is done; dry-run
// mode keeps it so the files can be inspected.
//
// The global --dry-run flag generates the configuration files as usual but
// performs no side effects: the copy to the target node and the ConfigMap
// patch are skipped.
package kboot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/safe"
	talosclient "github.com/siderolabs/talos/pkg/machinery/client"
	clientconfig "github.com/siderolabs/talos/pkg/machinery/client/config"
	talosk8s "github.com/siderolabs/talos/pkg/machinery/resources/k8s"
	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"

	"github.com/mmontes11/k8s-bootstrap/pkg/remotecopy"
	"github.com/mmontes11/k8s-bootstrap/pkg/talosconfig"
)

// lastAppliedAnnotation is the annotation kubectl apply records the applied
// object in; the ConfigMap patch keeps it in sync the same way.
const lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

// joinTalosFlags holds the values of the join talos flags: they are bound once,
// when the command is built, and read through the references the run function
// receives.
type joinTalosFlags struct {
	controlPlane     string
	targetNode       string
	kubeletExtraArgs string
}

// newJoinTalosCmd builds the join talos command.
func newJoinTalosCmd() *cobra.Command {
	var flags joinTalosFlags
	cmd := &cobra.Command{
		Use:   "talos",
		Short: "Generate the kubelet configuration files for a node joining a Talos control-plane",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runJoinTalos(cmd, &flags)
		},
	}
	cmd.Flags().StringVar(&flags.controlPlane, "control-plane", "", "Talos control-plane address (required)")
	cmd.Flags().StringVar(&flags.targetNode, "target-node", "", "Address of the node to configure (required)")
	cmd.Flags().StringVar(&flags.kubeletExtraArgs, "kubelet-extra-args", "", "Extra arguments appended to the kubelet invocation")
	return cmd
}

func runJoinTalos(cmd *cobra.Command, flags *joinTalosFlags) error {
	logger, err := cmdLogger(cmd)
	if err != nil {
		return err
	}

	controlPlane := flags.controlPlane
	if controlPlane == "" {
		return errors.New("--control-plane is required")
	}
	targetNode := flags.targetNode
	if targetNode == "" {
		return errors.New("--target-node is required")
	}
	kubeletExtraArgs := flags.kubeletExtraArgs

	// The command runs from a machine already pointed at the Talos
	// control-plane: the kubectl context and the talosctl endpoint must both
	// match it.
	talosCfg, err := talosControlPlaneConfig(controlPlane)
	if err != nil {
		return err
	}

	configDir, err := os.MkdirTemp("", "")
	if err != nil {
		return fmt.Errorf("error creating temporary directory: %w", err)
	}
	logger.Info("Using temporary directory", "path", configDir)

	// The directory holds the kubelet client credentials: a real run removes
	// it on every exit path; dry-run mode keeps it for inspection.
	if !dryRun {
		defer func() { _ = os.RemoveAll(configDir) }()
	}

	// Interrupting the command cancels the API calls it has in flight.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	talosClient, err := talosclient.New(ctx, talosclient.WithConfig(talosCfg))
	if err != nil {
		return fmt.Errorf("error creating Talos client: %w", err)
	}
	defer func() { _ = talosClient.Close() }()

	if err := generateKubeletFiles(ctx, talosClient, configDir, controlPlane, kubeletExtraArgs); err != nil {
		return err
	}
	return applyJoinTalos(logger, ctx, dryRun, configDir, targetNode, controlPlane)
}

// talosControlPlaneConfig checks the command runs from a machine pointed at
// the given Talos control-plane — the kubectl context server and the talosctl
// endpoint must both match it — and returns the talosctl configuration.
func talosControlPlaneConfig(controlPlane string) (*clientconfig.Config, error) {
	currentServer, err := kubeconfigServer()
	if err != nil {
		return nil, err
	}
	if currentServer != fmt.Sprintf("https://%s:6443", controlPlane) {
		return nil, fmt.Errorf("current kubectl context server (%s) does not match --control-plane (%s)",
			currentServer, controlPlane)
	}
	talosCfg, err := clientconfig.Open("")
	if err != nil {
		return nil, err
	}
	currentTalos, err := talosEndpoint(talosCfg)
	if err != nil {
		return nil, err
	}
	if currentTalos != controlPlane {
		return nil, fmt.Errorf("current talosctl endpoint (%s) does not match --control-plane (%s)",
			currentTalos, controlPlane)
	}
	return talosCfg, nil
}

// talosEndpoint returns the endpoint of the current talosctl configuration
// context, the same value talosctl config info reports.
func talosEndpoint(cfg *clientconfig.Config) (string, error) {
	if cfg.Context == "" {
		return "", errors.New("no talosctl context is set")
	}
	talosContext, ok := cfg.Contexts[cfg.Context]
	if !ok {
		return "", fmt.Errorf("talosctl context %q not found", cfg.Context)
	}
	if len(talosContext.Endpoints) == 0 {
		return "", errors.New("no endpoint is set in the talosctl context")
	}
	return talosContext.Endpoints[0], nil
}

// generateKubeletFiles fetches the kubeconfigs and the cluster CA from the
// control plane, points them at it, and renders the kubelet configuration and
// the kubelet service drop-in into configDir.
func generateKubeletFiles(ctx context.Context, talosClient *talosclient.Client, configDir,
	controlPlane, kubeletExtraArgs string,
) error {
	if err := fetchFile(ctx, talosClient, "/etc/kubernetes/kubeconfig-kubelet",
		filepath.Join(configDir, "kubelet.conf")); err != nil {
		return err
	}
	if err := fetchFile(ctx, talosClient, "/etc/kubernetes/bootstrap-kubeconfig",
		filepath.Join(configDir, "bootstrap-kubelet.conf")); err != nil {
		return err
	}
	if err := fetchFile(ctx, talosClient, "/etc/kubernetes/pki/ca.crt",
		filepath.Join(configDir, "ca.crt")); err != nil {
		return err
	}

	for _, name := range []string{"kubelet.conf", "bootstrap-kubelet.conf"} {
		if err := rewriteServer(filepath.Join(configDir, name), controlPlane); err != nil {
			return err
		}
	}

	clusterDomain, clusterDNS, err := kubeletConfig(ctx, talosClient)
	if err != nil {
		return err
	}

	kubeletConfiguration, err := talosconfig.NewKubeletConfig(clusterDomain, clusterDNS)
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(configDir, "config.yaml"), kubeletConfiguration); err != nil {
		return err
	}

	kubeletServiceDropIn, err := talosconfig.NewKubeletSystemdConfig(kubeletExtraArgs)
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(configDir, "20-talos.conf"), kubeletServiceDropIn); err != nil {
		return err
	}
	return nil
}

// applyJoinTalos copies the generated files to the target node and patches the
// kubeconfig-in-cluster ConfigMap. In dry-run mode both side effects are
// skipped and logged.
func applyJoinTalos(logger *slog.Logger, ctx context.Context, dryRun bool,
	configDir, targetNode, controlPlane string,
) error {
	if dryRun {
		logger.Info("Dry-run mode: skipping the copy of the config files to the target node",
			"target-node", targetNode)
		logger.Info("Dry-run mode: skipping the kubeconfig-in-cluster ConfigMap patch",
			"endpoint", controlPlane+":6443")
		return nil
	}

	if err := copyToNode(logger, configDir, targetNode); err != nil {
		return err
	}

	logger.Info("Patching kubeconfig-in-cluster ConfigMap", "endpoint", controlPlane+":6443")
	patched, err := patchConfigMap(logger, ctx, controlPlane)
	if err != nil {
		return err
	}
	if patched {
		logger.Info("ConfigMap patched successfully.")
	} else {
		logger.Info("ConfigMap already up to date.")
	}
	return nil
}

// fetchFile copies a file from the Talos control-plane node to a local path.
func fetchFile(ctx context.Context, talosClient *talosclient.Client, remotePath, localPath string) error {
	file, err := os.Create(localPath)
	if err != nil {
		return fmt.Errorf("error creating %s: %w", localPath, err)
	}
	defer func() { _ = file.Close() }()

	stream, err := talosClient.Read(ctx, remotePath)
	if err != nil {
		return fmt.Errorf("error reading %s from control plane: %w", remotePath, err)
	}
	defer func() { _ = stream.Close() }()

	if _, err := io.Copy(file, stream); err != nil {
		return fmt.Errorf("error reading %s from control plane: %w", remotePath, err)
	}
	return nil
}

// rewriteServer points the kubeconfig server entry at the Talos control-plane.
func rewriteServer(path, talosControlPlane string) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("error reading %s: %w", path, err)
	}
	return writeFile(path, talosconfig.RewriteServer(string(content), talosControlPlane))
}

// writeFile writes the given content to a path.
func writeFile(path, content string) error {
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return fmt.Errorf("error writing %s: %w", path, err)
	}
	return nil
}

// kubeletConfig reads the cluster domain and the DNS servers the control-plane
// runs kubelet with, from its KubeletConfig resource: Talos keeps the
// configuration of every component as Kubernetes-like resources exposed over
// COSI, the Common Operating System Interface — the resource API the Talos
// machinery client offers as talosClient.COSI — and KubeletConfig is the one
// Talos renders the control-plane kubelet from, so the joining node ends up
// with the same cluster domain and DNS.
func kubeletConfig(ctx context.Context, talosClient *talosclient.Client) (string, []string, error) {
	metadata := resource.NewMetadata(talosk8s.NamespaceName, talosk8s.KubeletConfigType,
		talosk8s.KubeletID, resource.VersionUndefined)
	kubeletConfig, err := safe.StateGet[*talosk8s.KubeletConfig](ctx, talosClient.COSI, metadata)
	if err != nil {
		return "", nil, fmt.Errorf("error reading kubeletconfig from control plane: %w", err)
	}
	return kubeletConfig.TypedSpec().ClusterDomain, kubeletConfig.TypedSpec().ClusterDNS, nil
}

// copyToNode copies the generated files to the kubelet directories on the
// target node over SSH/SFTP, the shared remotecopy utilities doing the
// connecting, the directory creation and the uploading. A file already on the
// node with the same content is not copied again, so running the command
// against an already-configured node leaves the node untouched.
func copyToNode(logger *slog.Logger, configDir, targetNode string) error {
	logger.Info("Copying config files to remote node", "target-node", targetNode)

	client, err := remotecopy.Dial(targetNode)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()

	copied := false
	for _, file := range []struct{ local, remote string }{
		{"bootstrap-kubelet.conf", "/etc/kubernetes/bootstrap-kubelet.conf"},
		{"kubelet.conf", "/etc/kubernetes/kubelet.conf"},
		{"ca.crt", "/etc/kubernetes/pki/ca.crt"},
		{"config.yaml", "/var/lib/kubelet/config.yaml"},
		{"20-talos.conf", "/usr/lib/systemd/system/kubelet.service.d/20-talos.conf"},
	} {
		local, err := os.ReadFile(filepath.Join(configDir, file.local))
		if err != nil {
			return fmt.Errorf("error reading %s: %w", file.local, err)
		}
		// A file that cannot be read is not known to be in place: the copy
		// brings the node to the generated state either way.
		remote, err := client.Read(file.remote)
		if err == nil && bytes.Equal(local, remote) {
			logger.Debug("Config file already up to date, not copying it again", "file", file.remote)
			continue
		}
		if err := client.Upload(filepath.Join(configDir, file.local), file.remote); err != nil {
			return err
		}
		copied = true
	}

	if copied {
		logger.Info("Config files copied successfully", "target-node", targetNode)
	} else {
		logger.Info("Config files already up to date", "target-node", targetNode)
	}
	return nil
}

// patchConfigMap replaces the in-cluster API server URL of the
// kubeconfig-in-cluster ConfigMap with the Talos control-plane API server. It
// is idempotent: when the ConfigMap already points at the control plane no
// update is issued, and it reports whether anything was patched.
func patchConfigMap(logger *slog.Logger, ctx context.Context, controlPlane string) (bool, error) {
	restConfig, err := kubeconfigClient().ClientConfig()
	if err != nil {
		return false, fmt.Errorf("error loading kubeconfig: %w", err)
	}
	clientset, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return false, fmt.Errorf("error creating Kubernetes client: %w", err)
	}

	configMaps := clientset.CoreV1().ConfigMaps("kube-system")
	configMap, err := configMaps.Get(ctx, "kubeconfig-in-cluster", metav1.GetOptions{})
	if err != nil {
		return false, fmt.Errorf("error reading kubeconfig-in-cluster ConfigMap: %w", err)
	}

	rewritten := talosconfig.RewriteConfigMapURLs(configMap.Data, controlPlane)
	if maps.Equal(configMap.Data, rewritten) {
		logger.Info("configmap/kubeconfig-in-cluster already up to date")
		return false, nil
	}

	configMap.Data = rewritten
	if err := setLastAppliedAnnotation(configMap); err != nil {
		return false, err
	}

	if _, err := configMaps.Update(ctx, configMap, metav1.UpdateOptions{}); err != nil {
		return false, fmt.Errorf("error updating kubeconfig-in-cluster ConfigMap: %w", err)
	}
	logger.Info("configmap/kubeconfig-in-cluster patched")
	return true, nil
}

// setLastAppliedAnnotation records the ConfigMap as applied, the way kubectl
// apply does, so a later apply of the object does not resurrect the old
// in-cluster API server URL. The recorded object matches what the former
// `kubectl get -o yaml | kubectl apply -f -` pipeline recorded: TypeMeta set,
// no managedFields (kubectl get hides them), and an empty annotations map when
// the object has no annotations of its own.
func setLastAppliedAnnotation(configMap *corev1.ConfigMap) error {
	record := configMap.DeepCopy()
	record.TypeMeta = metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"}
	record.ManagedFields = nil
	delete(record.Annotations, lastAppliedAnnotation)

	recorded, err := runtime.DefaultUnstructuredConverter.ToUnstructured(record)
	if err != nil {
		return fmt.Errorf("error recording last applied configuration: %w", err)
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
		return fmt.Errorf("error recording last applied configuration: %w", err)
	}

	if configMap.Annotations == nil {
		configMap.Annotations = map[string]string{}
	}
	configMap.Annotations[lastAppliedAnnotation] = string(annotation)
	return nil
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
