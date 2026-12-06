package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/mmontes11/k8s-bootstrap/pkg/kubeadmconfig"
)

// newKubeadmConfigCmd builds the kubeadm-config command: it generates the
// kubeadm join configuration an Ubuntu node needs to join a kubeadm cluster.
func newKubeadmConfigCmd() *cobra.Command {
	var (
		configPath        string
		apiServerEndpoint string
		token             string
		caCertHash        string
		labelKey          string
		labelValue        string
		taint             string
	)

	cmd := &cobra.Command{
		Use:   "kubeadm-config",
		Short: "Generate the kubeadm join configuration for a node",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if apiServerEndpoint == "" || token == "" || caCertHash == "" {
				return errors.New("api-server-endpoint, token and ca-cert-hash flags are mandatory")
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

			writer := cmd.OutOrStdout()
			if configPath != "" {
				fmt.Fprintf(writer, "Generating join configuration file: %v\n", configPath)
				file, err := os.Create(configPath)
				if err != nil {
					return fmt.Errorf("error opening %q file: %w", configPath, err)
				}
				defer func() { _ = file.Close() }()

				writer = file
			}

			if _, err := writer.Write([]byte(joinConfig)); err != nil {
				return fmt.Errorf("error writing join configuration: %w", err)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&configPath, "config-path", "",
		"Path where the join configuration will be written. For example: config/kubeadm-join.yaml."+
			"If not provided, stdout is used.")
	cmd.Flags().StringVar(&apiServerEndpoint, "api-server-endpoint", "",
		"API server endpoint used to bootstrap the Node. For example: 10.0.0.20:6443.")
	cmd.Flags().StringVar(&token, "token", "", "Token used to bootstrap the Node.")
	cmd.Flags().StringVar(&caCertHash, "ca-cert-hash", "", "CA certificate hash used to bootstrap the Node.")
	cmd.Flags().StringVar(&labelKey, "label-key", "", "Label key to be added to the Node.")
	cmd.Flags().StringVar(&labelValue, "label-value", "", "Label value to be added to the Node.")
	cmd.Flags().StringVar(&taint, "taint", "", "Taint to be added to the Node.")

	return cmd
}
