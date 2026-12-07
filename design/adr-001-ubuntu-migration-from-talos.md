---
title: "ADR-001: Migrate homelab nodes from Talos to Ubuntu"
status: "Proposed"
date: "2026-12-07"
authors: "mmontes"
tags: ["architecture", "decision", "talos", "ubuntu", "gpu", "capi", "gitops"]
supersedes: ""
superseded_by: ""
---

# ADR-001: Migrate homelab nodes from Talos to Ubuntu

## Status

**Proposed** — provisioning work is delivered in k8s-bootstrap PRs #32 and #36; the `compute-xlarge` migration itself has not happened yet.

## Context

The homelab workload cluster is fully Cluster API-managed (Proxmox infrastructure provider, `TalosControlPlane` v0.5.14, delivered from `mmontes11/k8s-management`), and every node currently runs Talos. The GPU node `compute-xlarge` (NVIDIA RTX PRO 4000 Blackwell, 24 GB) runs Talos v1.14.2 with the NVIDIA stack provided **by the OS image**, not by Kubernetes:

- Node labels show `extensions.talos.dev/nvidia-open-gpu-kernel-modules-lts: 580.178.04-v1.14.2` and `extensions.talos.dev/nvidia-container-toolkit-lts: 580.178.04-v1.19.1` — system extensions whose versions are pinned to the Talos release they are built against (the extension manifest describes them as "kernel modules built against a specific Talos version").
- gpu-operator is already deployed (`mmontes11/k8s-infrastructure` `infrastructure/gpu-operator/`, Flux HelmRelease from an OCIRepository), but with `driver.enabled: false` and `toolkit.enabled: false`, because on Talos those must come from the OS. Only the operands (device-plugin, gpu-feature-discovery, dcgm-exporter, validators) run as Pods.

The pinned driver is stale and the coupling makes it hard to move:

- `compute-xlarge` runs driver **580.178.04**. The NVIDIA R580 LTS branch left **active support on 2026-08-04** (security-fixes-only until 2028-08-04); the current branches are R595 (production, EOL 2027-03) and R620 (LTS, EOL 2029-09). Sidero's latest extensions release pins LTS 620.70.10 / production 595.112.13 / new-feature 615.71.10 — but those reach a node only via a newer Talos release.
- On Talos there is **no way to update the driver independently of the machine**: the driver lives in the immutable rootfs image, so any bump means a new image/schematic, a `talosctl upgrade` (A/B machine upgrade), and a reboot. Renovate cannot express "update the GPU driver" as a dependency PR; it can only bump Talos versions or schematic IDs, and the driver version follows whatever branch the shipped Talos release carries.
- Note (verified earlier in LAB-372 against upstream code): the often-repeated "1 GB boot partition blocks A/B upgrades for large images" motivation does **not** hold — the BOOT partition is 2 GiB on Talos ≥ 1.11 and A/B upgrade/rollback works on 1.14. The driver/OS coupling above is the real GPU-side motivation.

On Ubuntu 26.04 the same hardware stack is Kubernetes-native: gpu-operator runs the driver and the container toolkit as **DaemonSet Pods** (`nvidia-driver-daemonset`, `nvidia-container-toolkit-daemonset`), so driver and toolkit versions are just container image tags — updatable through the existing GitOps chain (HelmRelease ← OCIRepository ← renovate.json) without touching the OS. Ubuntu also ships the package equivalents of every Talos system extension the current nodes use (`btrfs-progs`, `open-iscsi`, `qemu-guest-agent`, `util-linux`, plus `lvm2`/`thin-provisioning-tools` for TopoLVM).

The trade-off is provisioning: the cluster's control plane stays Talos (CAPI `TalosControlPlane`), and a kubeadm-joined Ubuntu worker **cannot be provisioned through CAPI against it out of the box**. The LAB-423 evaluation traced this in the v1.10.4 provider sources and the live cluster: the CAPI-level chain (CA secret, kubeconfig, bootstrap token, `ControlPlaneInitialized` via the external-control-plane contract) works, but `kubeadm join` hard-requires the cluster-side `kubeadm-config` and `kubelet-config` ConfigMaps plus kubeadm-specific RBAC objects that a Talos control plane never creates — none exist in the workload cluster today. Seeding them out-of-band is "a DIY integration upstream neither documents nor supports". So the Ubuntu GPU node is provisioned **manually** with k8s-bootstrap instead of CAPI.

## Decision

Migrate the homelab nodes from Talos to **Ubuntu 26.04 provisioned by `mmontes11/k8s-bootstrap`**, keeping the CAPI/Talos control plane for now:

- Gate the Raspberry Pi-specific bootstrap actions behind hardware detection so the scripts run on any Ubuntu node (PR #32).
- Install the Ubuntu equivalents of the Talos system extensions from `config/talos.yaml`, and the TopoLVM host packages (`lvm2`, `thin-provisioning-tools`, `dm-thin-pool`/`btrfs` kernel modules).
- Provision the GPU node as **`gpu`**, a drop-in replacement for `compute-xlarge`: same label `node.mmontes.io/type=compute-xlarge` and same `NoSchedule` taint, so all existing workloads (TopoLVM, gpu-operator operands, llamacpp/opencode/vllm/ollama, buildkit, dcgm-exporter, node-exporter, rook, metallb) schedule unchanged — every reference across k8s-management, k8s-infrastructure and k8s-ai is label-based.
- On the Ubuntu GPU node, let gpu-operator deploy the **driver and container toolkit as Pods** (flip `driver.enabled`/`toolkit.enabled`), making them GitOps/renovate-updatable. `nvidia.com/gpu.present` comes from gpu-feature-discovery instead of the static Talos kubelet config.
- Join the existing Talos control plane via k8s-bootstrap (`scripts/talos-config.sh` flow), accepting manual provisioning as the trade-off.

## Consequences

### Positive

- **POS-001**: GPU driver and container toolkit become operator-managed DaemonSets — version bumps are container image tags flowing through HelmRelease/renovate.json, with no OS or machine upgrade and no node rebuild.
- **POS-002**: The node is no longer stuck on driver 580.178.04 (branch past active support); it can track R595/R620 immediately and keep up with NVIDIA branches at GPU-operator's cadence instead of Talos's.
- **POS-003**: The Talos-internalized tooling becomes ordinary apt packages (`btrfs-progs`, `open-iscsi`, `qemu-guest-agent`, `util-linux`, `lvm2`, `thin-provisioning-tools`) — inspectable, updatable, and debuggable with standard tooling (ssh, systemctl, journalctl, apt).
- **POS-004**: Standard Linux host semantics unblock host-level features that are awkward or impossible on Talos, including the DRA migration tracked in LAB-397.
- **POS-005**: The drop-in contract keeps the migration workload-neutral: labels/taints are unchanged, so no workload manifest in any repo needs to change; rollback is re-provisioning a Talos node.

### Negative

- **NEG-001**: The Ubuntu GPU node is provisioned **manually** (k8s-bootstrap) instead of CAPI, because `kubeadm join` against a `TalosControlPlane` requires `kubeadm-config`/`kubelet-config` ConfigMaps and kubeadm RBAC objects that Talos never creates (LAB-423: works only after out-of-band seeding, a DIY integration upstream neither documents nor supports). Node lifecycle loses CAPI automation (machine sets, automated rollouts) for that node.
- **NEG-002**: Migrated nodes lose Talos's immutable, declaratively-managed OS and its built-in hardening; OS maintenance (apt upgrades, kernel updates, reboots) becomes a manual/GitOps-owned responsibility.
- **NEG-003**: The conventional driver container compiles kernel modules against the *running* host kernel and pulls matching headers/tooling from the distro repos — kernel upgrades and driver-image availability stay coupled (precompiled containers remove the compile but are limited to validated kernel/branch combinations; on 26.04 that is kernel 7.0 / R595 only today). OS and driver remain coupled at the kernel level, just far more loosely than on Talos.
- **NEG-004**: The cluster becomes mixed-OS (Talos control plane + Ubuntu workers): two upgrade paths, two debugging models, and the control plane stays Talos-pinned until a separate CAPI migration decision.

## Alternatives Considered

### Stay on Talos, switch the schematic to the production/new-feature NVIDIA extensions

- **ALT-001**: **Description**: keep `compute-xlarge` on Talos but select `nvidia-open-gpu-kernel-modules-production` (or `-new-feature`) instead of `-lts` to get a newer driver branch (595.x / 615.x).
- **ALT-002**: **Rejection Reason**: the driver still ships inside the OS image — updating it still requires a new image plus a machine upgrade and reboot; Renovate still cannot bump the driver independently. It fixes branch freshness at best, not the update model.

### Stay on Talos, upgrade machines to newer Talos releases

- **ALT-003**: **Description**: upgrade `compute-xlarge` through Talos releases until the shipped extensions carry a current driver (Sidero's latest extensions pin LTS 620.70.10).
- **ALT-004**: **Rejection Reason**: same OS-coupled update model as ALT-001, plus repeated A/B machine upgrades (each a cordon/drain/reboot cycle) on the only GPU node, and the 620-based extensions only arrive with future Talos versions — the cadence is still Talos's, not the GPU stack's.

### Full CAPI migration of the workers (replace TalosControlPlane with KubeadmControlPlane)

- **ALT-005**: **Description**: move the control plane to CAPI-managed kubeadm so Ubuntu workers join through MachineSets with automatically-generated join credentials.
- **ALT-006**: **Rejection Reason**: much larger blast radius — control-plane migration (etcd, endpoints, certificates) on the whole cluster — and it is a separate decision from the node OS migration. LAB-423 evaluated the mixed setup instead and found it partially feasible only with DIY kubeadm-metadata seeding.

### CAPI-provision the Ubuntu GPU node with manually-seeded kubeadm metadata

- **ALT-007**: **Description**: keep CAPI for the `gpu` node and pre-create the missing `kubeadm-config`/`kubelet-config` ConfigMaps and RBAC objects out-of-band so `KubeadmConfigTemplate` join works against the Talos control plane.
- **ALT-008**: **Rejection Reason**: undocumented, unsupported DIY integration (LAB-423 verdict); fragile across provider upgrades. k8s-bootstrap provisioning of one node is the smaller, supported risk for now — revisit if CAPI provisioning of Ubuntu nodes becomes a requirement.

## GPU Operator Internals — Validation Findings

Validated against the gpu-operator v26.7.1 source (the deployed chart version), NVIDIA's platform-support documentation, and anonymous probes of the `nvcr.io/nvidia/driver` registry (December 2026).

### Host dependencies on the Ubuntu node

**No additional host packages are required** — the driver and toolkit run entirely as privileged Pods:

- The driver DaemonSet (`assets/state-driver/0500_daemonset.yaml` in the gpu-operator repo) runs a `k8s-driver-manager` init container plus the `nvcr.io/nvidia/driver` container, which installs the driver and loads the kernel modules. It mounts host paths (`/run/nvidia`, `/sys`, `/etc/os-release`, `/var/log`) but needs no host-side packages; the operator code contains no apt/rpm calls.
- The **conventional driver container compiles the kernel modules against the running host kernel**, downloading the matching kernel headers, GCC tooling, and OS packages from the distro repositories at install time (NVIDIA "Precompiled Driver Containers" and "Outdated Kernels" docs). Consequences for the `gpu` node:
  - It needs outbound access to the Ubuntu package archive at driver-install time (or a mirror via the `driver.repoConfig` ConfigMap).
  - The running kernel must be resolvable in those repos — don't run an outdated kernel; NVIDIA recommends disabling `unattended-upgrades` kernel updates to avoid drifting onto an unsupported kernel.
  - **Precompiled driver containers** avoid the download/compile entirely, but only for validated OS/kernel/branch combinations — on Ubuntu 26.04 that is kernel 7.0 (generic/NVIDIA/Azure/Azure-FDE/AWS/Oracle flavors), R595 branch only (`driver.usePrecompiled=true` + `driver.version=<branch>`).
- The operator detects the node OS from NFD labels and builds the driver image tag as `<version>-<osID><VERSION_ID>` (`controllers/state_manager.go:579-611`, applied at `controllers/object_controls.go:3434`) — on this cluster that resolves to `ubuntu26.04`. gpu-operator deploys its own NFD (already running in the homelab `gpu` namespace), so no extra setup.
- The toolkit configures the runtime via **CDI** (chart default `cdi.enabled: true` since v25.10) and needs containerd on the host: Ubuntu 26.04 is validated with containerd 2.0–2.4 (CRI-O is not listed for 26.04). The bootstrap-pinned `containerd.io 2.4.1` is in range.
- Firmware-level check (not a package): confirm secure boot is disabled on the `gpu`-node VM, or enroll a module-signing key, as with any Ubuntu GPU node.

### Ubuntu 26.04 support

- **Ubuntu 26.04 LTS is officially supported** by gpu-operator 26.7.x: the bare-metal/VM (GPU-passthrough) and cloud matrices list 26.04 with Kubernetes 1.33–1.37 (the cluster runs 1.37.1) and containerd 2.0–2.4. There is no Ubuntu 26.03 release — "26.03" is read as 26.04, the version k8s-bootstrap targets. (If the gpu-operator version was meant instead: 26.3.x is *deprecated*; the cluster runs 26.7.1, the supported line.)
- **Driver container availability on 26.04** (verified by manifest probes against nvcr.io): `-ubuntu26.04` tags exist for **595.91.07 and newer** (595.91.07, 595.112.07, 595.112.13, 610.57.04, 615.71.09, 615.71.10, 620.70.06, 620.70.10) — and for **no 580.x**. Migrating off Talos therefore forces a driver-branch jump to ≥ 595 (R580 is past active support anyway). The chart default for operator v26.7.1 is exactly 595.91.07, so the migration works with chart defaults.
- The RTX PRO 4000 Blackwell is not on NVIDIA's data-center support list, but the operator stack already runs against it in the homelab (device-plugin, dcgm-exporter, and the CUDA validator are green on `compute-xlarge` today) — the OS migration does not change that.

### Pinning driver/toolkit versions and renovate

The chart already exposes both pins as values (`deployments/gpu-operator/values.yaml` at v26.7.1): `driver.version: "595.91.07"` (image `nvcr.io/nvidia/driver`) and `toolkit.version: "v1.20.1"` (image `nvcr.io/nvidia/k8s/container-toolkit`). Setting them explicitly in the HelmRelease gives GitOps control independent of the operator default.

- **Toolkit — fully renovate-able**: `nvidia/nvidia-container-toolkit` publishes GitHub releases in the same format as the chart value (v1.20.2 is out), so a renovate `regex` custom manager with the `github-releases` datasource can update `toolkit.version` automatically.
- **Driver — no usable renovate datasource**: driver versions have no GitHub releases; the machine-readable index is `https://docs.nvidia.com/datacenter/tesla/drivers/releases.json` (branch → versions/dates/runfiles), which renovate cannot consume, and nvcr.io's tag listing returns no pagination token, so the docker datasource would only ever see the first 1000 tags. Driver bumps therefore either (a) ride the operator chart updates — the OCIRepository tag is already renovate-managed — or (b) need a small scheduled updater that reads releases.json and opens a PR against `driver.version`. Recommendation: pin `driver.version` explicitly now, rely on (a) for cadence, and revisit (b) only if driver freshness between operator releases becomes a problem.
- Version choice: pin the chart default **595.91.07** for the migration (the driver operator 26.7.1 is tested against; note R595 EOL is 2027-03), then move to **620.70.x** (LTS, EOL 2029-09 — the recommended driver of operator 26.7.3, and supported on any active branch) when the operator is upgraded.

## Implementation Notes

- **IMP-001**: Delivery is tracked in LAB-372: PR #32 (`feature-raspi-detection` — RPi gating, extension equivalents, TopoLVM host packages, `gpu` node plan) and PR #36 (`feature-talos-config-go` — `talos-config` Go port used to generate the join configuration).
- **IMP-002**: Flip gpu-operator's `driver.enabled`/`toolkit.enabled` to `true` for the Ubuntu `gpu` node in k8s-infrastructure `infrastructure/gpu-operator/gpu-operator-helmrelease.yaml` (currently `false` with a comment explaining the Talos OS coupling); the operand tolerations for `node.mmontes.io/type=compute-xlarge` already exist and stay. Also pin `driver.version` (595.91.07) and `toolkit.version` (v1.20.1) explicitly in the HelmRelease values and add a renovate `regex` custom manager for `toolkit.version` via the `github-releases` datasource (`nvidia/nvidia-container-toolkit`) — `driver.version` cannot be renovate-tracked directly (see the GPU Operator Internals section).
- **IMP-003**: Timeline per the issue: merge PRs → DRA support on `compute-xlarge` (LAB-397, explicitly out of scope of the bootstrap PRs) → migrate `compute-xlarge` to the new `gpu` node → adapt gpu-node taints/label selectors if needed.
- **IMP-004**: Known gap, deliberately left out of PR #32: Talos nodes boot with `net.ifnames=0` (`customization.extraKernelArgs` in `config/talos.yaml`) while Ubuntu uses predictable interface names; matching it needs a GRUB kernel-cmdline change, to be decided separately.
- **IMP-005**: Success criteria: the `gpu` node is Ready with the existing GPU workloads scheduled on it unchanged (label/taint-based), `nvidia.com/gpu.present` applied by gpu-feature-discovery, driver/toolkit running as operator-managed Pods, and a demonstrable driver update via a renovate/HelmRelease PR with no machine upgrade.

## References

- **REF-001**: Multica issues: LAB-372 (this migration), LAB-421 (talos-config Go port, PR #36), LAB-423 (CAPI/kubeadm-against-TalosControlPlane evaluation — the NEG-001 evidence), LAB-397 (DRA on the GPU node, out of scope).
- **REF-002**: k8s-bootstrap PRs #32 and #36; k8s-infrastructure `infrastructure/gpu-operator/gpu-operator-helmrelease.yaml` (driver/toolkit disabled for Talos); k8s-management `config/talos-nvidia.yaml` (the LTS-branch schematic) and `machineconfig/compute-xlarge.yaml`.
- **REF-003**: Upstream Talos verification in LAB-372 (boot partition is 2 GiB on Talos ≥ 1.11 per `pkg/machinery/imager/quirks/quirks.go`; A/B upgrade scheme per the official upgrade guide) — recorded as a comment on LAB-372.
- **REF-004**: `siderolabs/extensions` CHANGELOG (LTS/production/new-feature NVIDIA extension branches and their pinned driver versions); NVIDIA driver branch lifecycle (R580 active support ended 2026-08-04; R595 production; R620 LTS).
- **REF-005**: Talos docs: Upgrading Talos Linux; NVIDIA GPU (OSS drivers) — the OS-provided driver model this ADR moves away from.
- **REF-006**: gpu-operator internals (v26.7.1 tag): `assets/state-driver/0500_daemonset.yaml`, `controllers/state_manager.go:579-611` + `controllers/object_controls.go:3434` (OS-tag construction), `deployments/gpu-operator/values.yaml` (driver/toolkit version pins). NVIDIA docs: Platform Support (26.04 support matrix, precompiled-driver table), Precompiled Driver Containers, Outdated Kernels; `https://docs.nvidia.com/datacenter/tesla/drivers/releases.json` (machine-readable driver index); nvcr.io `nvidia/driver` manifest probes for `-ubuntu26.04` tag availability (December 2026).