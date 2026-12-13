package kboot

import (
	"errors"
	"fmt"

	"k8s.io/client-go/tools/clientcmd"
)

// kubeconfigClient returns the non-interactive client config of the current
// kubeconfig context, the config both join commands read the cluster with.
func kubeconfigClient() clientcmd.ClientConfig {
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(),
		&clientcmd.ConfigOverrides{},
	)
}

// kubeconfigServer returns the API server of the current kubeconfig context,
// the same value kubectl config view --minify reports.
func kubeconfigServer() (string, error) {
	rawConfig, err := kubeconfigClient().RawConfig()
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
	if cluster.Server == "" {
		return "", errors.New("the current kubeconfig context has no API server")
	}
	return cluster.Server, nil
}
