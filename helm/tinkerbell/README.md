# Tinkerbell Helm Chart

This Helm chart deploys Tinkerbell, the bare metal provisioning engine that supports network and ISO booting, BMC interactions, metadata service, and a workflow engine.

## Prerequisites

- Kubernetes 1.35+, or an older cluster with the `ImageVolume` feature gate enabled. Tinkerbell
  serves the CaptainOS OSIE from an OCI image that the pod mounts as an image volume. See
  [CaptainOS](#captainos).
- Helm 3.2.0+

## Installation

### Quick Start

```bash
# Get the pod CIDRs to set as trusted proxies
TRUSTED_PROXIES=$(kubectl get nodes -o jsonpath='{.items[*].spec.podCIDR}' | tr ' ' ',')

# Set the LoadBalancer IP for Tinkerbell services
LB_IP=192.168.2.116

helm upgrade --install tinkerbell . \
  --create-namespace \
  --namespace tinkerbell \
  --wait \
  --set "trustedProxies={${TRUSTED_PROXIES}}" \
  --set "publicIP=$LB_IP" \
  --set "deployment.agentImageTag=latest" \
  --set "deployment.imageTag=latest"
```

> [!NOTE]  
> The `--set "deployment.agentImageTag=latest"` and `--set "deployment.imageTag=latest"` are only needed when doing a `helm install` from the file location.

### Production Installation

For a production setup, configure the necessary parameters:

```bash
# Get the pod CIDRs to set as trusted proxies
TRUSTED_PROXIES=$(kubectl get nodes -o jsonpath='{.items[*].spec.podCIDR}' | tr ' ' ',')

# Set the LoadBalancer IP for Tinkerbell services
LB_IP=192.168.2.116

# Specify the Tinkerbell Helm chart version, here we use the latest release.
TINKERBELL_CHART_VERSION=$(basename $(curl -Ls -o /dev/null -w %{url_effective} https://github.com/tinkerbell-community/tinkerbell/releases/latest))

helm install tinkerbell oci://ghcr.io/tinkerbell-community/charts/tinkerbell \
  --version $TINKERBELL_CHART_VERSION \
  --create-namespace \
  --namespace tinkerbell \
  --wait \
  --set "trustedProxies={${TRUSTED_PROXIES}}" \
  --set "publicIP=$LB_IP"
```

### Optional Components

#### CaptainOS

[CaptainOS](https://github.com/tinkerbell/captain) is the OSIE (the in-memory operating system
that provisions the machine). Tinkerbell serves its kernel and initramfs itself, from an OCI
image that the pod mounts as an image volume at `deployment.envs.osie.imagePath`. There is no
separate artifacts file server, so nothing like `artifactsFileServer` is needed. The image volume
needs the `ImageVolume` Kubernetes feature, which is enabled by default in Kubernetes 1.35+ and
needs its feature gate on the kubelet and API server in 1.31 to 1.34.

```yaml
deployment:
  captainImage: ghcr.io/tinkerbell-community/captain/artifacts
  captainImageTag: v0.0.0-d1fdd9d-trixie
  envs:
    ipxe:
      httpScriptKernelName: vmlinuz    # served as vmlinuz-<arch>
      httpScriptInitrdName: initramfs  # served as initramfs-<arch>
```

The kernel and initramfs names must match the files in `captainImage`. The chart does not
derive them from a flavor, so set both when you use an image that names its files differently.
Other OSIEs, such as HookOS, are not deployed by this chart: serve them from your own file server
and point `deployment.envs.ipxe.httpScriptOsieUrl` at it.

#### Kube-vip

The Kube-vip section provides a Kubernetes LoadBalancer implementation. A LoadBalancer IP is required for Tinkerbell services.

```yaml
optional:
  kubevip:
    enabled: true
    image: ghcr.io/kube-vip/kube-vip:v1.0.0
```

## Required Values

| Parameter | Description | Default |
|-----------|-------------|---------|
| `publicIP` | Public IP for Tinkerbell services | `""` |
| `trustedProxies` | List of trusted proxy CIDRs | `[]` |

## Additional RBAC Rules

The `rbac.additionalRoleRules` field allows appending custom RBAC policy rules to the Tinkerbell role. Each entry follows the Kubernetes [PolicyRule](https://kubernetes.io/docs/reference/access-authn-authz/rbac/#role-and-clusterrole) schema. There are two mutually exclusive rule types:

**Resource-based rules** (for Kubernetes API resources like configmaps, pods, etc.):

- Required: `apiGroups`, `resources`, `verbs` (all must be arrays of strings)
- Optional: `resourceNames`

**Non-resource URL rules** (for non-resource endpoints like /healthz, /metrics):

- Required: `nonResourceURLs`, `verbs` (both must be arrays of strings)
- `apiGroups`, `resources`, and `resourceNames` must **not** be specified

Resource-based rule:

```bash
helm install tinkerbell . \
  --namespace tinkerbell \
  --set-json 'rbac.additionalRoleRules=[{"apiGroups":[""],"resources":["configmaps"],"verbs":["get","list"]}]'
```

Using `resourceNames` to restrict access to specific resources:

```bash
helm install tinkerbell . \
  --namespace tinkerbell \
  --set-json 'rbac.additionalRoleRules=[{"apiGroups":[""],"resources":["configmaps"],"resourceNames":["my-config"],"verbs":["get"]}]'
```

Non-resource URL rule:

```bash
helm install tinkerbell . \
  --namespace tinkerbell \
  --set-json 'rbac.additionalRoleRules=[{"nonResourceURLs":["/healthz","/metrics"],"verbs":["get"]}]'
```

> [!CAUTION]
> When `rbac.type` is `ClusterRole` (the default), additional rules grant **cluster-wide** access, not just within the release namespace.
> No content-level validation is performed on rule values. Users are responsible for following the principle of least privilege.
> Avoid wildcards (`*`) and privileged verbs (`escalate`, `bind`, `impersonate`) unless absolutely necessary.

## Examples

### Disabling specific services

```bash
helm install tinkerbell . \
  --namespace tinkerbell \
  --set deployment.envs.globals.enableSmee=false \
  --set deployment.envs.globals.enableTinkServer=false \
  --set deployment.envs.globals.enableTinkController=false
```

### Enable Auto-Enrollment

```bash
helm install tinkerbell . \
  --namespace tinkerbell \
  --set deployment.envs.tinkServer.autoEnrollmentEnabled=true
```

### Configure DHCP Mode

```bash
helm install tinkerbell . \
  --namespace tinkerbell \
  --set deployment.envs.smee.dhcpMode=auto-proxy
```

## Upgrading from Helm chart version 0.6.2

> [!IMPORTANT]
> Before upgrading ensure there are no actively running `workflows.tinkerbell.org` or `jobs.bmc.tinkerbell.org`.
> Once confirmed, changing the replica count to 0 for all Tinkerbell components will ensure no further reconciliation or processing occurs during the upgrade.

The CRDs from v0.6.2 have been updated in v0.19.x. There is no action required for users upgrading from v0.6.2 to v0.19.x.

- **No breaking changes** in the Custom Resource Definitions (CRDs)
- Additional status fields have been added to the Workflow CRD
- CRDs will be automatically updated when deploying the v0.19.x Helm chart

> [!Note]
> To disable automatic CRD migrations, use the flag `--set "deployment.envs.globals.enableCRDMigrations=false"` during deployment. If disabled, you must manually update CRDs (not covered in this guide).

For help migrating your `values.yaml` from 0.6.2 to 0.19.x, please refer to the [migration guide](../../docs/technical/HELM_VALUES_MIGRATION.md).

## Upgrading from the last fork release (v0.28.x)

The first start moves every stored Hardware, Workflow, Task, Policy and bmc Job to upstream's `v1alpha2` shape and takes a backup Secret of each in the release namespace (`kubectl get secret -n <namespace> -l tinkerbell.org/migration-backup=2`). The chart grants Secret `create`, `get` and `update` in that namespace only, through a Role that exists while `enableCRDMigrations` is true. Scale every client that writes these objects to zero first (Cluster API Provider Tinkerbell, the BMC discovery controller, Flux or Argo CD syncs, Terraform), keep `deployment.replicas: 1` and the default rolling update (`maxSurge: 0`), and wait for the pod to become ready. An object that cannot be moved without losing data stops the migration and is listed in the log; `--set deployment.envs.globals.migrationAllowLossy=true` (`TINKERBELL_MIGRATION_ALLOW_LOSSY`) lets it proceed and notes what it dropped. The procedure, the backups and how to roll back are in [Moving from v1alpha1 to v1alpha2](../../docs/technical/v1alpha2/MIGRATION.md).

## Additional Resources

- [Tinkerbell Documentation](https://tinkerbell.org)
- [GitHub Repository](https://github.com/tinkerbell/tinkerbell)
- [Community Slack](https://cloud-native.slack.com/archives/C01SRB41GMT)

## License

This project is licensed under the Apache License 2.0 - see the [`LICENSE`](../../LICENSE ) file for details.
