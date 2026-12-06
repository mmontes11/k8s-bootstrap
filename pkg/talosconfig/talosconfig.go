// Package talosconfig generates the kubelet configuration files an Ubuntu node
// needs to join a Talos control-plane, and rewrites the fetched kubeconfigs and
// the kubeconfig-in-cluster ConfigMap to use the control-plane API server.
package talosconfig

import (
	"bytes"
	"fmt"
	"strings"
	"text/template"
)

const (
	kubeletKubeconfigArgs = "--bootstrap-kubeconfig=/etc/kubernetes/bootstrap-kubelet.conf --kubeconfig=/etc/kubernetes/kubelet.conf"
	kubeletConfigArgs     = "--config=/var/lib/kubelet/config.yaml"
)

// NewKubeletConfiguration renders the KubeletConfiguration file copied to
// /var/lib/kubelet/config.yaml in the target node. clusterDomain and clusterDNS
// are the values read from the Talos control-plane kubeletconfig.
func NewKubeletConfiguration(clusterDomain, clusterDNS string) (string, error) {
	tpl := createTpl("kubelet-configuration", `kind: KubeletConfiguration
apiVersion: kubelet.config.k8s.io/v1beta1
authentication:
  anonymous:
    enabled: false
  webhook:
    enabled: true
  x509:
    clientCAFile: /etc/kubernetes/pki/ca.crt
authorization:
  mode: Webhook
clusterDomain: "{{ .ClusterDomain }}"
clusterDNS: {{ .ClusterDNS }}
runtimeRequestTimeout: "0s"
containerRuntimeEndpoint: unix:///run/containerd/containerd.sock
cgroupDriver: systemd
serverTLSBootstrap: true
`)

	buf := new(bytes.Buffer)
	if err := tpl.Execute(buf, struct{ ClusterDomain, ClusterDNS string }{clusterDomain, clusterDNS}); err != nil {
		return "", fmt.Errorf("error rendering kubelet configuration: %v", err)
	}
	return buf.String(), nil
}

// NewKubeletServiceDropIn renders the systemd drop-in copied to
// /usr/lib/systemd/system/kubelet.service.d/20-talos.conf in the target node.
// kubeletExtraArgs is appended to the kubelet invocation as is.
func NewKubeletServiceDropIn(kubeletExtraArgs string) (string, error) {
	tpl := createTpl("kubelet-service-drop-in", `[Service]
EnvironmentFile=-/etc/default/kubelet
ExecStart=
ExecStart=/usr/bin/kubelet {{ .KubeletKubeconfigArgs }} {{ .KubeletConfigArgs }} {{ .KubeletExtraArgs }}
`)

	buf := new(bytes.Buffer)
	data := struct{ KubeletKubeconfigArgs, KubeletConfigArgs, KubeletExtraArgs string }{
		kubeletKubeconfigArgs, kubeletConfigArgs, kubeletExtraArgs,
	}
	if err := tpl.Execute(buf, data); err != nil {
		return "", fmt.Errorf("error rendering kubelet service drop-in: %v", err)
	}
	return buf.String(), nil
}

// RewriteServer points every cluster entry of the given kubeconfig at the Talos
// control-plane API server. Each line containing "server:" is truncated at its
// first colon and replaced with ": https://<talosControlPlane>:6443".
func RewriteServer(content, talosControlPlane string) string {
	server := fmt.Sprintf("https://%s:6443", talosControlPlane)
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if !strings.Contains(line, "server:") {
			continue
		}
		lines[i] = line[:strings.Index(line, ":")] + ": " + server
	}
	return strings.Join(lines, "\n")
}

// RewriteConfigMapURLs replaces the in-cluster API server URL of the
// kubeconfig-in-cluster ConfigMap with the Talos control-plane API server.
func RewriteConfigMapURLs(content, talosControlPlane string) string {
	return strings.ReplaceAll(content, "https://127.0.0.1:7445", fmt.Sprintf("https://%s:6443", talosControlPlane))
}

func createTpl(name, t string) *template.Template {
	return template.Must(template.New(name).Parse(t))
}
