package talosconfig

import (
	"maps"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestNewKubeletConfiguration(t *testing.T) {
	tests := []struct {
		name          string
		clusterDomain string
		clusterDNS    []string
		wantConfig    string
	}{
		{
			name:          "cluster domain and DNS servers",
			clusterDomain: "cluster.local",
			clusterDNS:    []string{"10.43.0.10"},
			wantConfig: `kind: KubeletConfiguration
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
clusterDomain: "cluster.local"
clusterDNS: [
    "10.43.0.10"
]
runtimeRequestTimeout: "0s"
containerRuntimeEndpoint: unix:///run/containerd/containerd.sock
cgroupDriver: systemd
serverTLSBootstrap: true
`,
		},
		{
			name:          "multiple DNS servers",
			clusterDomain: "cluster.local",
			clusterDNS:    []string{"10.43.0.10", "10.43.0.20"},
			wantConfig: `kind: KubeletConfiguration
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
clusterDomain: "cluster.local"
clusterDNS: [
    "10.43.0.10",
    "10.43.0.20"
]
runtimeRequestTimeout: "0s"
containerRuntimeEndpoint: unix:///run/containerd/containerd.sock
cgroupDriver: systemd
serverTLSBootstrap: true
`,
		},
		{
			name:          "empty cluster domain and DNS servers",
			clusterDomain: "",
			wantConfig: `kind: KubeletConfiguration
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
clusterDomain: ""
clusterDNS: []
runtimeRequestTimeout: "0s"
containerRuntimeEndpoint: unix:///run/containerd/containerd.sock
cgroupDriver: systemd
serverTLSBootstrap: true
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config, err := NewKubeletConfiguration(tt.clusterDomain, tt.clusterDNS)
			if diff := cmp.Diff(tt.wantConfig, config); diff != "" {
				t.Errorf("unexpected kubelet configuration (want, got):\n%s", diff)
			}
			if err != nil {
				t.Errorf("expect error to not have occurred, got: %v", err)
			}
		})
	}
}

func TestNewKubeletServiceDropIn(t *testing.T) {
	tests := []struct {
		name             string
		kubeletExtraArgs string
		wantDropIn       string
	}{
		{
			name:             "no extra args",
			kubeletExtraArgs: "",
			wantDropIn: "[Service]\n" +
				"EnvironmentFile=-/etc/default/kubelet\n" +
				"ExecStart=\n" +
				"ExecStart=/usr/bin/kubelet --bootstrap-kubeconfig=/etc/kubernetes/bootstrap-kubelet.conf " +
				"--kubeconfig=/etc/kubernetes/kubelet.conf --config=/var/lib/kubelet/config.yaml \n",
		},
		{
			name:             "extra args",
			kubeletExtraArgs: "--node-labels=node.mmontes.io/type=gpu --register-with-taints=node.mmontes.io/type=gpu:NoSchedule",
			wantDropIn: "[Service]\n" +
				"EnvironmentFile=-/etc/default/kubelet\n" +
				"ExecStart=\n" +
				"ExecStart=/usr/bin/kubelet --bootstrap-kubeconfig=/etc/kubernetes/bootstrap-kubelet.conf " +
				"--kubeconfig=/etc/kubernetes/kubelet.conf --config=/var/lib/kubelet/config.yaml " +
				"--node-labels=node.mmontes.io/type=gpu " +
				"--register-with-taints=node.mmontes.io/type=gpu:NoSchedule\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dropIn, err := NewKubeletServiceDropIn(tt.kubeletExtraArgs)
			if diff := cmp.Diff(tt.wantDropIn, dropIn); diff != "" {
				t.Errorf("unexpected kubelet service drop-in (want, got):\n%s", diff)
			}
			if err != nil {
				t.Errorf("expect error to not have occurred, got: %v", err)
			}
		})
	}
}

func TestRewriteServer(t *testing.T) {
	kubeconfig := `apiVersion: v1
clusters:
- cluster:
    certificate-authority-data: LS0tCg==
    server: https://127.0.0.1:6443
  name: default
contexts:
- context:
    cluster: default
    user: default
  name: default
current-context: default
kind: Config
users:
- name: default
  user:
    client-certificate-data: LS0tCg==
    client-key-data: LS0tCg==
`

	tests := []struct {
		name              string
		content           string
		talosControlPlane string
		want              string
	}{
		{
			name:              "rewrite the server entry",
			content:           kubeconfig,
			talosControlPlane: "cp.test.internal",
			want: `apiVersion: v1
clusters:
- cluster:
    certificate-authority-data: LS0tCg==
    server: https://cp.test.internal:6443
  name: default
contexts:
- context:
    cluster: default
    user: default
  name: default
current-context: default
kind: Config
users:
- name: default
  user:
    client-certificate-data: LS0tCg==
    client-key-data: LS0tCg==
`,
		},
		{
			name:              "rewrite every server entry",
			content:           "clusters:\n- server: https://127.0.0.1:6443\n- server:https://10.0.0.1:6443\n",
			talosControlPlane: "cp.test.internal",
			want:              "clusters:\n- server: https://cp.test.internal:6443\n- server: https://cp.test.internal:6443\n",
		},
		{
			name:              "no server entry",
			content:           "kind: Config\nclusters:\n- name: default\n",
			talosControlPlane: "cp.test.internal",
			want:              "kind: Config\nclusters:\n- name: default\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rewritten := RewriteServer(tt.content, tt.talosControlPlane)
			if diff := cmp.Diff(tt.want, rewritten); diff != "" {
				t.Errorf("unexpected rewritten kubeconfig (want, got):\n%s", diff)
			}
		})
	}
}

func TestRewriteConfigMapURLs(t *testing.T) {
	tests := []struct {
		name              string
		data              map[string]string
		talosControlPlane string
		want              map[string]string
	}{
		{
			name:              "replace every occurrence",
			data:              map[string]string{"kubeconfig": "server: https://127.0.0.1:7445\npath: https://127.0.0.1:7445/apis\n"},
			talosControlPlane: "cp.test.internal",
			want:              map[string]string{"kubeconfig": "server: https://cp.test.internal:6443\npath: https://cp.test.internal:6443/apis\n"},
		},
		{
			name:              "no occurrence",
			data:              map[string]string{"kubeconfig": "server: https://127.0.0.1:6443\n"},
			talosControlPlane: "cp.test.internal",
			want:              map[string]string{"kubeconfig": "server: https://127.0.0.1:6443\n"},
		},
		{
			name:              "rewrite every key",
			data:              map[string]string{"kubeconfig": "server: https://127.0.0.1:7445", "other": "server: https://127.0.0.1:7445"},
			talosControlPlane: "cp.test.internal",
			want:              map[string]string{"kubeconfig": "server: https://cp.test.internal:6443", "other": "server: https://cp.test.internal:6443"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inputCopy := maps.Clone(tt.data)
			rewritten := RewriteConfigMapURLs(tt.data, tt.talosControlPlane)
			if diff := cmp.Diff(tt.want, rewritten); diff != "" {
				t.Errorf("unexpected rewritten ConfigMap data (want, got):\n%s", diff)
			}
			if diff := cmp.Diff(inputCopy, tt.data); diff != "" {
				t.Errorf("input data must not be modified (want, got):\n%s", diff)
			}
		})
	}
}
