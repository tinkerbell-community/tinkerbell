# CaptainOS

[CaptainOS](https://github.com/tinkerbell/captain) is the Operating System Installation Environment (OSIE) that this repository's Helm chart serves. The chart has no HookOS option and no separate OSIE file server Deployment; see [Using HookOS instead](#using-hookos-instead).

## Prerequisites

CaptainOS uses Kubernetes [ImageVolumes](https://kubernetes.io/docs/concepts/storage/volumes/#image) to mount its artifacts into the Tinkerbell pod, which serves them itself. The ImageVolume feature gate must be enabled on your Kubernetes cluster.

| Kubernetes Version | ImageVolume | Default |
|--------------------|-------------|---------|
| 1.31 - 1.32        | Alpha       | false   |
| 1.33 - 1.34        | Beta        | false   |
| 1.35+              | Beta        | true    |

For versions where the default is `false`, you must explicitly enable the `ImageVolume` feature gate on both the kubelet and the API server. If ImageVolume is not enabled, pods using CaptainOS image volumes will fail to be created by the API server.

Reference: <https://kubernetes.io/docs/reference/command-line-tools-reference/feature-gates/>

## Helm Values

The chart always mounts the CaptainOS artifacts image into the Tinkerbell pod and serves it from there:

```yaml
deployment:
  captainImage: ghcr.io/tinkerbell-community/captain/artifacts
  captainImageTag: v0.0.0-d1fdd9d-trixie
  envs:
    osie:
      imagePath: /var/lib/images   # where the image volume is mounted in the pod
    ipxe:
      httpScriptKernelName: vmlinuz    # Smee appends -<arch>
      httpScriptInitrdName: initramfs  # Smee appends -<arch>
```

- `deployment.captainImage` and `deployment.captainImageTag` are the CaptainOS artifacts image.
- `deployment.envs.osie.imagePath` is the directory the image volume is mounted at, and the directory Smee serves OSIE files from.
- `deployment.envs.ipxe.httpScriptKernelName` and `deployment.envs.ipxe.httpScriptInitrdName` name the kernel and initramfs that the iPXE script boots. Smee adds the architecture at runtime, so with the defaults an x86_64 machine boots `vmlinuz-x86_64` and `initramfs-x86_64`.

The chart does not derive the kernel and initramfs names from a CaptainOS flavor. The defaults match the files in the fork's `captainImage`; set both names when you use an image whose files are named differently, such as the upstream CaptainOS artifacts image.

> [!NOTE]
> The upstream CaptainOS artifacts have the following naming conventions.
> See the [CaptainOS documentation](https://github.com/tinkerbell/captain) for more details.
> | Artifact | Convention | Example |
> | -------- | ---------- | ------- |
> | kernel | `vmlinuz-<flavor>-<architecture>` | `vmlinuz-trixie-full-x86_64` |
> | initramfs | `initramfs-<flavor>-<architecture>` | `initramfs-trixie-full-x86_64` |
> | ISO | `captainos-<flavor>-<architecture>.iso` | `captainos-trixie-full-x86_64.iso` |
>
> To boot them, set `httpScriptKernelName` to `vmlinuz-<flavor>` and `httpScriptInitrdName` to `initramfs-<flavor>`.

## ISO Boot

The upstream artifacts image includes the CaptainOS ISOs. To serve them through Smee's ISO patching, point `deployment.envs.iso.upstreamUrl` at a file server that serves the ISO:

```yaml
deployment:
  envs:
    iso:
      upstreamUrl: "http://<artifacts file server>:7173/captainos-trixie-full-x86_64.iso"
```

## Using HookOS Instead

The chart does not deploy HookOS. Serve the HookOS artifacts from a file server of your own, and point Smee at it and at the HookOS file names:

```yaml
deployment:
  envs:
    ipxe:
      httpScriptOsieUrl: "http://<artifacts file server>:7173"
      httpScriptKernelName: vmlinuz
      httpScriptInitrdName: initramfs
```

## Per-Hardware Kernel and Initrd Configuration

The kernel and initrd filenames set in the Helm values apply globally. To override them for one machine, set the `osie` fields on its Hardware. `tinkerbell.org/v1alpha2` is the stored version; `v1alpha1` Hardware is still served, with `spec.interfaces[].netboot.osie.{baseURL,kernel,initrd}`, through the conversion webhook (see [the v1alpha2 migration](v1alpha2/MIGRATION.md)).

```yaml
apiVersion: tinkerbell.org/v1alpha2
kind: Hardware
metadata:
  name: my-machine
  namespace: tinkerbell
spec:
  osie:
    kernelURL: "http://192.168.2.117:7173/vmlinuz-trixie-full-x86_64"
    initrdURL: "http://192.168.2.117:7173/initramfs-trixie-full-x86_64"
  # ... interfaces, boot options and the rest of the Hardware
```

- `osie.kernelURL` overrides the URL the kernel is downloaded from.
- `osie.initrdURL` overrides the URL the initrd is downloaded from.

When set on a Hardware resource, these values take precedence over the global Helm values for that machine. The full v1alpha2 Hardware shape is in [hardware.yaml](v1alpha2/hardware.yaml).
