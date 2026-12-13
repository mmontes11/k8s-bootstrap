# Local development environment: every cluster and node the kboot join
# commands talk to is provisioned in local Docker by a make target, so a
# developer reproduces by hand exactly what the e2e suite (make test) runs
# automatically — the suite drives these same targets with its own resource
# names and state directory.
#
# The targets never join a node to a cluster: the kboot join commands only
# prepare a node (copy the configuration files, patch the in-cluster
# ConfigMap), so the Ubuntu node stays configured but unjoined, exactly like a
# node an operator prepares before running the join themselves. No
# LoadBalancer (MetalLB or similar) is needed: kboot talks to the API ports
# the targets publish on 127.0.0.1 directly.

##@ Development

## Directory holding the development environment state: cluster configs,
## SSH credentials and the target node address. Gitignored; every target
## regenerates what it needs, so deleting it between runs is safe.
DEV_DIR ?= $(shell pwd)/.dev

## Resource names. The e2e suite overrides these to keep its runs isolated
## from a developer's environment.
TALOS_CLUSTER_NAME ?= kboot-dev
KIND_CLUSTER_NAME ?= kboot-kubeadm
# The kind node image pins the Kubernetes version the join configuration is
# validated against.
KIND_NODE_IMAGE ?= kindest/node:v1.37.0
NODE_CONTAINER_NAME ?= kboot-node-ubuntu
NODE_NETWORK_NAME ?= $(NODE_CONTAINER_NAME)-network
NODE_IMAGE ?= ubuntu:24.04

## Address the development clusters publish the Kubernetes and Talos APIs on.
CONTROL_PLANE ?= 127.0.0.1

.PHONY: cluster-talos
cluster-talos: cluster-talos-clean talosctl ## Provision a single-control-plane Talos cluster in Docker; writes the talosconfig and the kubeconfig, rewritten for $(CONTROL_PLANE), to DEV_DIR.
	KUBECONFIG=$(DEV_DIR)/kubeconfig.merge $(TALOSCTL) cluster create docker \
		--name $(TALOS_CLUSTER_NAME) \
		--workers 0 \
		--exposed-ports 6443:6443/tcp,50000:50000/tcp \
		--talosconfig-destination $(DEV_DIR)/talosconfig.generated
	@cp $(DEV_DIR)/talosconfig.generated $(DEV_DIR)/talosconfig.original
	@$(TALOSCTL) --talosconfig $(DEV_DIR)/talosconfig.generated kubeconfig $(DEV_DIR)/kubeconfig.generated --merge=false --nodes $(CONTROL_PLANE)
	@cp $(DEV_DIR)/kubeconfig.generated $(DEV_DIR)/kubeconfig.original
	@sed -E "s|server: .*|server: https://$(CONTROL_PLANE):6443|" $(DEV_DIR)/kubeconfig.generated > $(DEV_DIR)/kubeconfig
	@$(TALOSCTL) --talosconfig $(DEV_DIR)/talosconfig.generated config endpoint $(CONTROL_PLANE)
	@mv $(DEV_DIR)/talosconfig.generated $(DEV_DIR)/talosconfig
	@echo "Talos cluster $(TALOS_CLUSTER_NAME) ready: talosconfig and kubeconfig in $(DEV_DIR)"

.PHONY: cluster-talos-clean
cluster-talos-clean: ## Destroy the Talos cluster and remove the containers, the network and the state it left behind.
	-$(TALOSCTL) cluster destroy --name $(TALOS_CLUSTER_NAME) >/dev/null 2>&1 || true
	@for id in $$($(DOCKER) ps -aq --filter name=$(TALOS_CLUSTER_NAME)); do $(DOCKER) rm -f $$id >/dev/null; done
	-$(DOCKER) network rm $(TALOS_CLUSTER_NAME) >/dev/null 2>&1 || true
	-rm -rf $(HOME)/.talos/clusters/$(TALOS_CLUSTER_NAME)

.PHONY: cluster-kubeadm
cluster-kubeadm: cluster-kubeadm-clean kind ## Provision a kubeadm cluster with kind; writes its kubeconfig to DEV_DIR/kind-kubeconfig.
	$(KIND) create cluster --name $(KIND_CLUSTER_NAME) --image $(KIND_NODE_IMAGE) --kubeconfig $(DEV_DIR)/kind-kubeconfig
	@echo "kind cluster $(KIND_CLUSTER_NAME) ready: kubeconfig in $(DEV_DIR)/kind-kubeconfig"

.PHONY: cluster-kubeadm-clean
cluster-kubeadm-clean: ## Delete the kind cluster.
	-$(KIND) delete cluster --name $(KIND_CLUSTER_NAME) >/dev/null 2>&1 || true

.PHONY: node-ubuntu
node-ubuntu: node-ubuntu-clean ## Start an Ubuntu container simulating a node to join, with the SSH credentials kboot needs in DEV_DIR/home and its address in DEV_DIR/node-address.
	@mkdir -p $(DEV_DIR)/home/.ssh
	$(DOCKER) network create $(NODE_NETWORK_NAME) >/dev/null
	$(DOCKER) run -d --name $(NODE_CONTAINER_NAME) --network $(NODE_NETWORK_NAME) $(NODE_IMAGE) bash -c 'set -e; apt-get update -qq; DEBIAN_FRONTEND=noninteractive apt-get install -y -qq openssh-server iproute2; install -d -m 700 /run/sshd /root/.ssh; chmod 700 /root; ssh-keygen -q -t ed25519 -f /etc/ssh/host_ed25519 -N ""; exec /usr/sbin/sshd -D -e -h /etc/ssh/host_ed25519'
	@echo "Waiting for the node sshd to listen on port 22..."
	@deadline=$$(($$(date +%s) + 180)); until $(DOCKER) exec $(NODE_CONTAINER_NAME) ss -tnal 2>/dev/null | grep -q ":22 "; do if [ $$(date +%s) -ge $$deadline ]; then echo "the node sshd did not start listening on port 22 within 180s" >&2; exit 1; fi; sleep 2; done
	@$(DOCKER) exec $(NODE_CONTAINER_NAME) ssh-keygen -q -t ed25519 -f /tmp/id_ed25519 -N "" -C kboot
	@$(DOCKER) cp $(NODE_CONTAINER_NAME):/tmp/id_ed25519 $(DEV_DIR)/home/.ssh/id_ed25519
	@$(DOCKER) cp $(NODE_CONTAINER_NAME):/tmp/id_ed25519.pub $(DEV_DIR)/home/.ssh/id_ed25519.pub
	@chmod 600 $(DEV_DIR)/home/.ssh/id_ed25519
	@$(DOCKER) exec -i $(NODE_CONTAINER_NAME) bash -c 'cat > /root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys' < $(DEV_DIR)/home/.ssh/id_ed25519.pub
	@host_key=$$($(DOCKER) exec $(NODE_CONTAINER_NAME) cat /etc/ssh/host_ed25519.pub); node_address=$$($(DOCKER) inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}' $(NODE_CONTAINER_NAME) | awk '{print $$1}'); echo "$$node_address $$host_key" > $(DEV_DIR)/home/.ssh/known_hosts; echo "$$node_address" > $(DEV_DIR)/node-address; chmod 644 $(DEV_DIR)/home/.ssh/known_hosts
	@echo "Node $(NODE_CONTAINER_NAME) ready at $$(cat $(DEV_DIR)/node-address): SSH credentials in $(DEV_DIR)/home/.ssh"

.PHONY: node-ubuntu-clean
node-ubuntu-clean: ## Remove the node container and its network.
	-$(DOCKER) rm -f $(NODE_CONTAINER_NAME) >/dev/null 2>&1 || true
	-$(DOCKER) network rm $(NODE_NETWORK_NAME) >/dev/null 2>&1 || true

.PHONY: cluster-clean
cluster-clean: cluster-talos-clean cluster-kubeadm-clean node-ubuntu-clean ## Destroy every development cluster and node.

## Environment the run targets execute kboot with: the development cluster
## credentials and the SSH identity node-ubuntu generated.
DEV_KBOOT_ENV = HOME=$(DEV_DIR)/home TALOSCONFIG=$(DEV_DIR)/talosconfig KUBECONFIG=$(DEV_DIR)/kubeconfig

RUN_TALOS_FLAGS ?= --control-plane=$(CONTROL_PLANE) --target-node=$$(cat $(DEV_DIR)/node-address)

.PHONY: run-talos
run-talos: build ## Run kboot join talos against the development environment (needs cluster-talos and node-ubuntu). Override with RUN_TALOS_FLAGS to target another cluster.
	$(DEV_KBOOT_ENV) bin/kboot join talos $(RUN_TALOS_FLAGS)

RUN_KUBEADM_FLAGS ?= --config-path=$(DEV_DIR)/kubeadm-join.yaml --target-node=$$(cat $(DEV_DIR)/node-address) --target-path=/root/config/kubeadm-join.yaml

.PHONY: run-kubeadm
run-kubeadm: build ## Run kboot join kubeadm against the development environment (needs cluster-talos and node-ubuntu). Override with RUN_KUBEADM_FLAGS to target another cluster.
	$(DEV_KBOOT_ENV) bin/kboot join kubeadm $(RUN_KUBEADM_FLAGS)

.PHONY: nodes
nodes: kubectl ## List the nodes of the development Kubernetes clusters: the Talos cluster and the kind cluster, whichever is provisioned.
	@if [ -f $(DEV_DIR)/kubeconfig ]; then \
		echo "== Talos cluster $(TALOS_CLUSTER_NAME) =="; \
		$(KUBECTL) --kubeconfig $(DEV_DIR)/kubeconfig get nodes -o wide; \
	else \
		echo "Talos cluster $(TALOS_CLUSTER_NAME): not provisioned (run make cluster-talos)"; \
	fi
	@if [ -f $(DEV_DIR)/kind-kubeconfig ]; then \
		echo "== kind cluster $(KIND_CLUSTER_NAME) =="; \
		$(KUBECTL) --kubeconfig $(DEV_DIR)/kind-kubeconfig get nodes -o wide; \
	else \
		echo "kind cluster $(KIND_CLUSTER_NAME): not provisioned (run make cluster-kubeadm)"; \
	fi
