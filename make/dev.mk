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
TALOS_CLUSTER_NAME ?= kboot-talos
NODE_CONTAINER_NAME ?= kboot-ubuntu
NODE_NETWORK_NAME ?= $(NODE_CONTAINER_NAME)-network
NODE_IMAGE ?= ubuntu:26.04
## Image node-ubuntu builds from docker/node/Dockerfile on top of NODE_IMAGE.
NODE_IMAGE_BUILT ?= kboot-node:$(subst :,_,$(NODE_IMAGE))

## Address the development clusters publish the Kubernetes and Talos APIs on.
CONTROL_PLANE ?= 127.0.0.1

# talosctl names the Docker network after the cluster and creates it with the
# --subnet CIDR (default 10.5.0.0/24), which fails when that pool overlaps a
# network already on the machine; it re-uses only a network it owns (labels
# talos.owned and talos.cluster.name) whose subnet matches --subnet. Creating
# the network up front, without a subnet, lets Docker allocate a free pool
# itself, and the ownership labels make talosctl re-use it.
#
# The target checks the API ports it publishes before creating anything, so a
# port already taken by another process fails fast instead of leaving a
# half-created cluster behind.
.PHONY: cluster-talos
cluster-talos: cluster-talos-delete talosctl ## Provision a single-control-plane Talos cluster in Docker; writes the talosconfig and the kubeconfig, rewritten for $(CONTROL_PLANE), to DEV_DIR.
	@for port in 6443 50000; do \
		if (exec 3<>/dev/tcp/$(CONTROL_PLANE)/$$port) 2>/dev/null; then \
			echo "port $$port on $(CONTROL_PLANE) is already in use: stop whatever is bound to it (a leftover cluster? run 'make cluster-delete') and retry" >&2; \
			exit 1; \
		fi; \
	done
	$(DOCKER) network create \
		--label talos.owned=true \
		--label talos.cluster.name=$(TALOS_CLUSTER_NAME) \
		$(TALOS_CLUSTER_NAME) >/dev/null
	@subnet=$$($(DOCKER) network inspect -f '{{(index .IPAM.Config 0).Subnet}}' $(TALOS_CLUSTER_NAME)); \
	echo "Network $(TALOS_CLUSTER_NAME) on the Docker-assigned subnet $$subnet"; \
	KUBECONFIG=$(DEV_DIR)/kubeconfig.merge $(TALOSCTL) cluster create docker \
		--name $(TALOS_CLUSTER_NAME) \
		--subnet $$subnet \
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

# talosctl refuses to overwrite an existing kubeconfig file, so the cluster
# configs a previous cluster-talos run wrote to DEV_DIR are removed here too:
# leaving them behind fails the next run and mixes stale credentials with the
# new cluster.
.PHONY: cluster-talos-delete
cluster-talos-delete: ## Destroy the Talos cluster and remove the containers, the network and the state it left behind.
	-$(TALOSCTL) cluster destroy --name $(TALOS_CLUSTER_NAME) >/dev/null 2>&1 || true
	@for id in $$($(DOCKER) ps -aq --filter name=$(TALOS_CLUSTER_NAME)); do $(DOCKER) rm -f $$id >/dev/null; done
	-$(DOCKER) network rm $(TALOS_CLUSTER_NAME) >/dev/null 2>&1 || true
	-rm -rf $(HOME)/.talos/clusters/$(TALOS_CLUSTER_NAME)
	-rm -f $(DEV_DIR)/kubeconfig* $(DEV_DIR)/talosconfig*

.PHONY: node-ubuntu
node-ubuntu: node-ubuntu-delete ## Start an Ubuntu container simulating a node to join, with the SSH credentials kboot needs in DEV_DIR/home and its address in DEV_DIR/node-address.
	@mkdir -p $(DEV_DIR)/home/.ssh
	$(DOCKER) network create $(NODE_NETWORK_NAME) >/dev/null
	$(DOCKER) build --build-arg NODE_IMAGE=$(NODE_IMAGE) -t $(NODE_IMAGE_BUILT) -f docker/node/Dockerfile docker/node
	$(DOCKER) run -d --name $(NODE_CONTAINER_NAME) --network $(NODE_NETWORK_NAME) $(NODE_IMAGE_BUILT)
	@echo "Waiting for the node sshd to listen on port 22..."
	@deadline=$$(($$(date +%s) + 300)); \
	until $(DOCKER) exec $(NODE_CONTAINER_NAME) ss -tnal 2>/dev/null | grep -q ":22 "; do \
		if [ $$(date +%s) -ge $$deadline ]; then echo "the node sshd did not start listening on port 22 within 300s" >&2; exit 1; fi; \
		if [ $$($(DOCKER) inspect -f '{{.State.Running}}' $(NODE_CONTAINER_NAME) 2>/dev/null) != "true" ]; then \
			echo "the node container exited before sshd started listening; its logs:" >&2; $(DOCKER) logs $(NODE_CONTAINER_NAME) >&2 || true; exit 1; \
		fi; \
		sleep 2; \
	done
	@$(DOCKER) exec $(NODE_CONTAINER_NAME) ssh-keygen -q -t ed25519 -f /tmp/id_ed25519 -N "" -C kboot
	@$(DOCKER) cp $(NODE_CONTAINER_NAME):/tmp/id_ed25519 $(DEV_DIR)/home/.ssh/id_ed25519
	@$(DOCKER) cp $(NODE_CONTAINER_NAME):/tmp/id_ed25519.pub $(DEV_DIR)/home/.ssh/id_ed25519.pub
	@chmod 600 $(DEV_DIR)/home/.ssh/id_ed25519
	@$(DOCKER) exec -i $(NODE_CONTAINER_NAME) bash -c 'cat > /root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys' < $(DEV_DIR)/home/.ssh/id_ed25519.pub
	@host_key=$$($(DOCKER) exec $(NODE_CONTAINER_NAME) cat /etc/ssh/host_ed25519.pub); node_address=$$($(DOCKER) inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}' $(NODE_CONTAINER_NAME) | awk '{print $$1}'); echo "$$node_address $$host_key" > $(DEV_DIR)/home/.ssh/known_hosts; echo "$$node_address" > $(DEV_DIR)/node-address; chmod 644 $(DEV_DIR)/home/.ssh/known_hosts
	@echo "Node $(NODE_CONTAINER_NAME) ready at $$(cat $(DEV_DIR)/node-address): SSH credentials in $(DEV_DIR)/home/.ssh"

.PHONY: node-ubuntu-delete
node-ubuntu-delete: ## Remove the node container and its network.
	-$(DOCKER) rm -f $(NODE_CONTAINER_NAME) >/dev/null 2>&1 || true
	-$(DOCKER) network rm $(NODE_NETWORK_NAME) >/dev/null 2>&1 || true

.PHONY: cluster-delete
cluster-delete: cluster-talos-delete node-ubuntu-delete ## Destroy every development cluster and node and remove the development state.
	rm -rf $(DEV_DIR)

## Environment the run targets execute kboot with: the development cluster
## credentials and the SSH identity node-ubuntu generated.
DEV_KBOOT_ENV = HOME=$(DEV_DIR)/home TALOSCONFIG=$(DEV_DIR)/talosconfig KUBECONFIG=$(DEV_DIR)/kubeconfig

.PHONY: cluster-info
cluster-info: ## Print the KUBECONFIG and TALOSCONFIG paths of the development cluster, ready to export.
	@echo "KUBECONFIG=$(abspath $(DEV_DIR)/kubeconfig) TALOSCONFIG=$(abspath $(DEV_DIR)/talosconfig)"

.PHONY: run-talos
run-talos: build ## Run kboot join talos against the development environment (needs cluster-talos and node-ubuntu).
	$(DEV_KBOOT_ENV) bin/kboot join talos --control-plane=$(CONTROL_PLANE) --target-node=$$(cat $(DEV_DIR)/node-address)

.PHONY: run-kubeadm
run-kubeadm: build ## Run kboot join kubeadm against the development environment (needs cluster-talos and node-ubuntu).
	$(DEV_KBOOT_ENV) bin/kboot join kubeadm --config-path=$(DEV_DIR)/kubeadm-join.yaml --target-node=$$(cat $(DEV_DIR)/node-address) --target-path=/root/config/kubeadm-join.yaml
