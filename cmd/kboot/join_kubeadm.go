package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/mmontes11/k8s-bootstrap/pkg/kubeadmconfig"
	"github.com/mmontes11/k8s-bootstrap/pkg/remotecopy"
)

// bootstrapTokenPattern matches a bootstrap token in the id.secret format
// kubeadm accepts: six lowercase alphanumeric characters, a dot and sixteen.
var bootstrapTokenPattern = regexp.MustCompile(`^[a-z0-9]{6}\.[a-z0-9]{16}$`)

// newJoinKubeadmCmd builds the join kubeadm command: it generates the kubeadm
// join configuration an Ubuntu node needs to join a kubeadm cluster.
//
// The --api-server-endpoint, --token and --ca-cert-hash flags are optional:
// when omitted, the values are derived from the cluster with Go libraries —
// the endpoint from the current kubeconfig context, the CA hash from the
// kube-root-ca.crt ConfigMap and the token as a bootstrap token Secret, the
// way `kubeadm token create` does — instead of shelling out to kubectl,
// kubeadm and openssl.
//
// The --target-node and --target-path flags copy the generated configuration
// to the node over SSH/SFTP with the shared pkg/remotecopy utilities, so the
// file does not have to be copied by hand before node.sh runs.
//
// The global --dry-run flag generates the configuration as usual but performs
// no side effects: the copy to the target node is skipped, and when the token
// is derived it is generated locally instead of creating the bootstrap token
// Secret in the cluster.
func newJoinKubeadmCmd() *cobra.Command {
	var (
		configPath        string
		apiServerEndpoint string
		token             string
		caCertHash        string
		labelKey          string
		labelValue        string
		taint             string
		targetNode        string
		targetPath        string
	)

	cmd := &cobra.Command{
		Use:   "kubeadm",
		Short: "Generate the kubeadm join configuration for a node",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if targetNode != "" && targetPath == "" {
				return errors.New("--target-path is required when --target-node is provided")
			}
			if targetNode == "" && targetPath != "" {
				return errors.New("--target-path requires --target-node")
			}
			if err := checkTokenFormat(token); err != nil {
				return err
			}

			dryRun, _ := cmd.Flags().GetBool("dry-run")

			logger, err := cmdLogger(cmd)
			if err != nil {
				return err
			}

			// Interrupting the command cancels the API calls it has in flight.
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			clientConfig := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
				clientcmd.NewDefaultClientConfigLoadingRules(),
				&clientcmd.ConfigOverrides{},
			)

			if apiServerEndpoint == "" {
				apiServerEndpoint, err = kubeconfigEndpoint(clientConfig)
				if err != nil {
					return err
				}
				logger.Info("Derived API server endpoint from the current kubeconfig context", "endpoint", apiServerEndpoint)
			}

			caCertHash, token, err = deriveClusterValues(ctx, logger, clientConfig, caCertHash, token, dryRun)
			if err != nil {
				return err
			}

			opts := []kubeadmconfig.Option{
				kubeadmconfig.WithAPIServerEndpoint(apiServerEndpoint),
				kubeadmconfig.WithToken(token),
				kubeadmconfig.WithCACertHash(caCertHash),
			}
			if labelKey != "" && labelValue != "" {
				opts = append(opts, kubeadmconfig.WithLabel(labelKey, labelValue))
			}
			if taint != "" {
				opts = append(opts, kubeadmconfig.WithTaint(taint))
			}

			joinConfig, err := kubeadmconfig.NewJoinConfig(opts...)
			if err != nil {
				return fmt.Errorf("error getting join configuration: %w", err)
			}

			// The generated configuration is written to --config-path when
			// provided, to stdout otherwise; when it is copied to a target
			// node it comes from that file, or from a temporary one when
			// there is no local file.
			if configPath != "" {
				logger.Info("Generating join configuration file", "path", configPath)
				file, err := os.Create(configPath)
				if err != nil {
					return fmt.Errorf("error opening %q file: %w", configPath, err)
				}
				defer func() { _ = file.Close() }()

				if _, err := file.Write([]byte(joinConfig)); err != nil {
					return fmt.Errorf("error writing join configuration: %w", err)
				}
			} else if targetNode == "" {
				if _, err := cmd.OutOrStdout().Write([]byte(joinConfig)); err != nil {
					return fmt.Errorf("error writing join configuration: %w", err)
				}
			}

			if targetNode != "" {
				if dryRun {
					logger.Info("Dry-run mode: skipping the copy of the join configuration to the target node",
						"target-node", targetNode, "target-path", targetPath)
				} else if err := copyConfigToNode(logger, joinConfig, configPath, targetNode, targetPath); err != nil {
					return err
				}
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&configPath, "config-path", "",
		"Path where the join configuration will be written. For example: config/kubeadm-join.yaml."+
			"If not provided, stdout is used.")
	cmd.Flags().StringVar(&apiServerEndpoint, "api-server-endpoint", "",
		"API server endpoint used to bootstrap the Node. For example: 10.0.0.20:6443."+
			"Derived from the current kubeconfig context when not provided.")
	cmd.Flags().StringVar(&token, "token", "",
		"Token used to bootstrap the Node. A bootstrap token is created in the cluster when not provided, "+
			"generated locally without creating the Secret in --dry-run mode.")
	cmd.Flags().StringVar(&caCertHash, "ca-cert-hash", "",
		"CA certificate hash used to bootstrap the Node. Derived from the cluster CA when not provided.")
	cmd.Flags().StringVar(&labelKey, "label-key", "", "Label key to be added to the Node.")
	cmd.Flags().StringVar(&labelValue, "label-value", "", "Label value to be added to the Node.")
	cmd.Flags().StringVar(&taint, "taint", "", "Taint to be added to the Node.")
	cmd.Flags().StringVar(&targetNode, "target-node", "",
		"Address of the node to copy the join configuration to. The configuration is copied over SSH/SFTP; "+
			"--target-path is required.")
	cmd.Flags().StringVar(&targetPath, "target-path", "",
		"Path the join configuration is copied to on the target node. Requires --target-node.")

	return cmd
}

// checkTokenFormat fails on a --token value that is not a bootstrap token:
// the flag is validated here so a typo fails at generation time instead of on
// the joining node, where a malformed token surfaces as an opaque TLS
// bootstrap error. An empty token is fine: one is derived from the cluster.
func checkTokenFormat(token string) error {
	if token != "" && !bootstrapTokenPattern.MatchString(token) {
		return errors.New("--token must be a bootstrap token in the id.secret format " +
			"(six lowercase alphanumeric characters, a dot and sixteen), as kubeadm token create prints")
	}
	return nil
}

// copyConfigToNode copies the generated join configuration to the target node
// over SSH/SFTP. When the configuration has no local file of its own it comes
// from a temporary one.
func copyConfigToNode(logger *slog.Logger, joinConfig, configPath, targetNode, targetPath string) error {
	source := configPath
	if source == "" {
		tmpFile, err := os.CreateTemp("", "kubeadm-join-*.yaml")
		if err != nil {
			return fmt.Errorf("error creating temporary file: %w", err)
		}
		defer func() { _ = os.Remove(tmpFile.Name()) }()

		if _, err := tmpFile.Write([]byte(joinConfig)); err != nil {
			return fmt.Errorf("error writing temporary file: %w", err)
		}
		if err := tmpFile.Close(); err != nil {
			return fmt.Errorf("error closing temporary file: %w", err)
		}
		source = tmpFile.Name()
	}

	logger.Debug("Copying the join configuration", "source", source)
	logger.Info("Copying join configuration to remote node", "target-node", targetNode)
	client, err := remotecopy.Dial(targetNode)
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()

	if err := client.Upload(source, targetPath); err != nil {
		return err
	}
	logger.Info("Join configuration copied", "target-node", targetNode, "target-path", targetPath)
	return nil
}

// kubeconfigEndpoint returns the API server of the current kubeconfig context
// without its scheme, the value the former join-config script derived with
// kubectl config view.
func kubeconfigEndpoint(clientConfig clientcmd.ClientConfig) (string, error) {
	rawConfig, err := clientConfig.RawConfig()
	if err != nil {
		return "", fmt.Errorf("error reading kubeconfig: %w", err)
	}
	kubectlContext, ok := rawConfig.Contexts[rawConfig.CurrentContext]
	if !ok {
		return "", fmt.Errorf("current kubeconfig context %q not found", rawConfig.CurrentContext)
	}
	cluster, ok := rawConfig.Clusters[kubectlContext.Cluster]
	if !ok {
		return "", fmt.Errorf("cluster %q of context %q not found", kubectlContext.Cluster, rawConfig.CurrentContext)
	}
	endpoint := strings.TrimPrefix(strings.TrimPrefix(cluster.Server, "https://"), "http://")
	if endpoint == "" {
		return "", errors.New("the current kubeconfig context has no API server")
	}
	return endpoint, nil
}

// deriveClusterValues fills in the bootstrap values that were not provided as
// flags, deriving them from the cluster the kubeconfig points at: the CA
// certificate hash from the kube-root-ca.crt ConfigMap and the token as a
// bootstrap token Secret, the way `kubeadm token create` does. In dry-run mode
// the cluster is not mutated: the token is generated locally — the same
// generator `kubeadm token create` uses — and no Secret is created for it.
func deriveClusterValues(ctx context.Context, logger *slog.Logger, clientConfig clientcmd.ClientConfig,
	caCertHash, token string, dryRun bool,
) (string, string, error) {
	if caCertHash != "" && token != "" {
		return caCertHash, token, nil
	}

	restConfig, err := clientConfig.ClientConfig()
	if err != nil {
		return "", "", fmt.Errorf("error loading kubeconfig: %w", err)
	}
	clientset, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return "", "", fmt.Errorf("error creating Kubernetes client: %w", err)
	}

	if caCertHash == "" {
		caCertHash, err = clusterCACertHash(ctx, clientset)
		if err != nil {
			return "", "", err
		}
		logger.Info("Derived CA certificate hash from the kube-root-ca.crt ConfigMap", "ca-cert-hash", caCertHash)
	}

	if token == "" {
		if dryRun {
			// Dry-run does not mutate the cluster: the token is mocked
			// locally and the bootstrap token Secret is not created. The
			// generated configuration carries a token no node can use until
			// a real run creates it.
			token, _, err = kubeadmconfig.NewBootstrapToken(time.Now())
			if err != nil {
				return "", "", err
			}
			// The token is never displayed over stdout — not even its ID.
			logger.Info("Dry-run mode: mocking the bootstrap token without creating the Secret in the cluster",
				"expires-in", kubeadmconfig.BootstrapTokenTTL)
		} else {
			token, err = createBootstrapToken(ctx, clientset)
			if err != nil {
				return "", "", err
			}
			// The token is never displayed over stdout — not even its ID.
			logger.Info("Created bootstrap token", "expires-in", kubeadmconfig.BootstrapTokenTTL)
		}
	}

	return caCertHash, token, nil
}

// clusterCACertHash reads the cluster CA from the kube-root-ca.crt ConfigMap
// and returns its discovery hash.
func clusterCACertHash(ctx context.Context, clientset *kubernetes.Clientset) (string, error) {
	configMap, err := clientset.CoreV1().ConfigMaps("kube-system").Get(ctx, "kube-root-ca.crt", metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("error reading kube-root-ca.crt ConfigMap: %w", err)
	}
	caCert, ok := configMap.Data["ca.crt"]
	if !ok || caCert == "" {
		return "", errors.New("kube-root-ca.crt ConfigMap has no ca.crt entry")
	}
	return kubeadmconfig.CACertHash([]byte(caCert))
}

// createBootstrapToken creates the bootstrap token Secret in the cluster and
// returns the token, the way `kubeadm token create` does.
func createBootstrapToken(ctx context.Context, clientset *kubernetes.Clientset) (string, error) {
	token, secret, err := kubeadmconfig.NewBootstrapToken(time.Now())
	if err != nil {
		return "", err
	}
	if _, err := clientset.CoreV1().Secrets("kube-system").Create(ctx, secret, metav1.CreateOptions{}); err != nil {
		return "", fmt.Errorf("error creating bootstrap token Secret: %w", err)
	}
	return token, nil
}
