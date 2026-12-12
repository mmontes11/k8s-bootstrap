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
// Running it against an already-configured node is idempotent: the files are
// copied again unchanged and the ConfigMap patch is skipped.
//
// The global --dry-run flag generates the configuration files as usual but
// performs no side effects: the copy to the target node and the ConfigMap
// patch are skipped.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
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
	"k8s.io/client-go/tools/clientcmd"

	"github.com/mmontes11/k8s-bootstrap/pkg/remotecopy"
	"github.com/mmontes11/k8s-bootstrap/pkg/talosconfig"
)

// lastAppliedAnnotation is the annotation kubectl apply records the applied
// object in; the ConfigMap patch keeps it in sync the same way.
const lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

// newJoinTalosCmd builds the join talos command.
func newJoinTalosCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "talos",
		Short: "Generate the kubelet configuration files for a node joining a Talos control-plane",
		Run: func(cmd *cobra.Command, _ []string) {
			runJoinTalos(cmd)
		},
	}
	cmd.Flags().String("control-plane", "", "Talos control-plane address (required)")
	cmd.Flags().String("target-node", "", "Address of the node to configure (required)")
	cmd.Flags().String("kubelet-extra-args", "", "Extra arguments appended to the kubelet invocation")
	return cmd
}

func runJoinTalos(cmd *cobra.Command) {
	// Fatal errors keep the former script's stderr contract: "Error: <message>",
	// without timestamps.
	log.SetFlags(0)
	log.SetPrefix("Error: ")

	logger, err := cmdLogger(cmd)
	if err != nil {
		log.Fatalf("%v", err)
	}

	controlPlane, _ := cmd.Flags().GetString("control-plane")
	if controlPlane == "" {
		log.Fatalf("--control-plane is required.")
	}
	targetNode, _ := cmd.Flags().GetString("target-node")
	if targetNode == "" {
		log.Fatalf("--target-node is required.")
	}
	kubeletExtraArgs, _ := cmd.Flags().GetString("kubelet-extra-args")
	dryRun, _ := cmd.Flags().GetBool("dry-run")

	// The command runs from a machine already pointed at the Talos
	// control-plane: the kubectl context and the talosctl endpoint must both
	// match it.
	currentServer := kubeconfigServer()
	if currentServer != fmt.Sprintf("https://%s:6443", controlPlane) {
		log.Fatalf("Current kubectl context server (%s) does not match --control-plane (%s)",
			currentServer, controlPlane)
	}
	talosCfg, err := clientconfig.Open("")
	if err != nil {
		log.Fatalf("%v", err)
	}
	currentTalos := talosEndpoint(talosCfg)
	if currentTalos != controlPlane {
		log.Fatalf("Current talosctl endpoint (%s) does not match --control-plane (%s)",
			currentTalos, controlPlane)
	}

	configDir, err := os.MkdirTemp("", "")
	if err != nil {
		log.Fatalf("Error creating temporary directory: %v", err)
	}
	logger.Info("Using temporary directory", "path", configDir)

	// Interrupting the command cancels the API calls it has in flight.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	talosClient, err := talosclient.New(ctx, talosclient.WithConfig(talosCfg))
	if err != nil {
		log.Fatalf("Error creating Talos client: %v", err)
	}
	defer func() { _ = talosClient.Close() }()

	fetchFile(ctx, talosClient, "/etc/kubernetes/kubeconfig-kubelet", filepath.Join(configDir, "kubelet.conf"))
	fetchFile(ctx, talosClient, "/etc/kubernetes/bootstrap-kubeconfig", filepath.Join(configDir, "bootstrap-kubelet.conf"))
	fetchFile(ctx, talosClient, "/etc/kubernetes/pki/ca.crt", filepath.Join(configDir, "ca.crt"))

	for _, name := range []string{"kubelet.conf", "bootstrap-kubelet.conf"} {
		rewriteServer(filepath.Join(configDir, name), controlPlane)
	}

	clusterDomain, clusterDNS := kubeletConfig(ctx, talosClient)

	kubeletConfiguration, err := talosconfig.NewKubeletConfiguration(clusterDomain, clusterDNS)
	if err != nil {
		log.Fatalf("Error generating kubelet configuration: %v", err)
	}
	writeFile(filepath.Join(configDir, "config.yaml"), kubeletConfiguration)

	kubeletServiceDropIn, err := talosconfig.NewKubeletServiceDropIn(kubeletExtraArgs)
	if err != nil {
		log.Fatalf("Error generating kubelet service drop-in: %v", err)
	}
	writeFile(filepath.Join(configDir, "20-talos.conf"), kubeletServiceDropIn)

	if dryRun {
		logger.Info("Dry-run mode: skipping the copy of the config files to the target node",
			"target-node", targetNode)
	} else {
		copyToNode(logger, configDir, targetNode)
	}

	if dryRun {
		logger.Info("Dry-run mode: skipping the kubeconfig-in-cluster ConfigMap patch",
			"endpoint", controlPlane+":6443")
	} else {
		logger.Info("Patching kubeconfig-in-cluster ConfigMap", "endpoint", controlPlane+":6443")
		if patchConfigMap(logger, ctx, controlPlane) {
			logger.Info("ConfigMap patched successfully.")
		} else {
			logger.Info("ConfigMap already up to date.")
		}
	}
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
		log.Fatalf("Error reading kubeconfig: %v", err)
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
		log.Fatalf("no talosctl context is set")
	}
	talosContext, ok := cfg.Contexts[cfg.Context]
	if !ok {
		log.Fatalf("talosctl context %q not found", cfg.Context)
	}
	if len(talosContext.Endpoints) == 0 {
		return ""
	}
	return talosContext.Endpoints[0]
}

// fetchFile copies a file from the Talos control-plane node to a local path.
func fetchFile(ctx context.Context, talosClient *talosclient.Client, remotePath, localPath string) {
	file, err := os.Create(localPath)
	if err != nil {
		log.Fatalf("Error creating %s: %v", localPath, err)
	}
	defer func() { _ = file.Close() }()

	stream, err := talosClient.Read(ctx, remotePath)
	if err != nil {
		log.Fatalf("Error reading %s from control plane: %v", remotePath, err)
	}
	defer func() { _ = stream.Close() }()

	if _, err := io.Copy(file, stream); err != nil {
		log.Fatalf("Error reading %s from control plane: %v", remotePath, err)
	}
}

// rewriteServer points the kubeconfig server entry at the Talos control-plane.
func rewriteServer(path, talosControlPlane string) {
	content, err := os.ReadFile(path)
	if err != nil {
		log.Fatalf("Error reading %s: %v", path, err)
	}
	writeFile(path, talosconfig.RewriteServer(string(content), talosControlPlane))
}

// writeFile writes the given content to a path.
func writeFile(path, content string) {
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		log.Fatalf("Error writing %s: %v", path, err)
	}
}

// kubeletConfig reads the cluster domain and DNS servers from the Talos
// control-plane kubeletconfig.
func kubeletConfig(ctx context.Context, talosClient *talosclient.Client) (string, []string) {
	metadata := resource.NewMetadata(talosk8s.NamespaceName, talosk8s.KubeletConfigType,
		talosk8s.KubeletID, resource.VersionUndefined)
	kubeletConfig, err := safe.StateGet[*talosk8s.KubeletConfig](ctx, talosClient.COSI, metadata)
	if err != nil {
		log.Fatalf("Error reading kubeletconfig from control plane: %v", err)
	}
	return kubeletConfig.TypedSpec().ClusterDomain, kubeletConfig.TypedSpec().ClusterDNS
}

// copyToNode copies the generated files to the kubelet directories on the
// target node over SSH/SFTP, the shared remotecopy utilities doing the
// connecting, the directory creation and the uploading.
func copyToNode(logger *slog.Logger, configDir, targetNode string) {
	logger.Info("Copying config files to remote node", "target-node", targetNode)

	client, err := remotecopy.Dial(targetNode)
	if err != nil {
		log.Fatalf("Error %v", err)
	}
	defer func() { _ = client.Close() }()

	for _, file := range []struct{ local, remote string }{
		{"bootstrap-kubelet.conf", "/etc/kubernetes/bootstrap-kubelet.conf"},
		{"kubelet.conf", "/etc/kubernetes/kubelet.conf"},
		{"ca.crt", "/etc/kubernetes/pki/ca.crt"},
		{"config.yaml", "/var/lib/kubelet/config.yaml"},
		{"20-talos.conf", "/usr/lib/systemd/system/kubelet.service.d/20-talos.conf"},
	} {
		if err := client.Upload(filepath.Join(configDir, file.local), file.remote); err != nil {
			log.Fatalf("Error %v", err)
		}
	}

	logger.Info("Config files copied successfully", "target-node", targetNode)
}

// patchConfigMap replaces the in-cluster API server URL of the
// kubeconfig-in-cluster ConfigMap with the Talos control-plane API server. It
// is idempotent: when the ConfigMap already points at the control plane no
// update is issued, and it reports whether anything was patched.
func patchConfigMap(logger *slog.Logger, ctx context.Context, controlPlane string) bool {
	clientConfig := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(),
		&clientcmd.ConfigOverrides{},
	)
	restConfig, err := clientConfig.ClientConfig()
	if err != nil {
		log.Fatalf("Error loading kubeconfig: %v", err)
	}
	clientset, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		log.Fatalf("Error creating Kubernetes client: %v", err)
	}

	configMaps := clientset.CoreV1().ConfigMaps("kube-system")
	configMap, err := configMaps.Get(ctx, "kubeconfig-in-cluster", metav1.GetOptions{})
	if err != nil {
		log.Fatalf("Error reading kubeconfig-in-cluster ConfigMap: %v", err)
	}

	rewritten := talosconfig.RewriteConfigMapURLs(configMap.Data, controlPlane)
	if maps.Equal(configMap.Data, rewritten) {
		logger.Info("configmap/kubeconfig-in-cluster already up to date")
		return false
	}

	configMap.Data = rewritten
	setLastAppliedAnnotation(configMap)

	if _, err := configMaps.Update(ctx, configMap, metav1.UpdateOptions{}); err != nil {
		log.Fatalf("Error updating kubeconfig-in-cluster ConfigMap: %v", err)
	}
	logger.Info("configmap/kubeconfig-in-cluster patched")
	return true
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
		log.Fatalf("Error recording last applied configuration: %v", err)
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
		log.Fatalf("Error recording last applied configuration: %v", err)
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
