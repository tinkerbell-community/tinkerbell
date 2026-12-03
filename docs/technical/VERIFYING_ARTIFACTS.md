# Verifying release artifacts

CI signs every container image and Helm chart it publishes, with keyless [Sigstore](https://www.sigstore.dev/) signatures tied to the workflow that built it. There are no keys to fetch.

| Artifact | Signed with | SBOM |
| --- | --- | --- |
| `ghcr.io/tinkerbell-community/tinkerbell`, `ghcr.io/tinkerbell-community/tink-agent` | cosign | SPDX, attached to the image by BuildKit |
| `ghcr.io/tinkerbell-community/tinkerbell:<version>-embedded` (the embedded variant) | cosign | SPDX, attached to the image by BuildKit |
| `oci://ghcr.io/tinkerbell-community/charts/tinkerbell` | cosign | none |

Images have been signed since `v0.27.0`. The image SBOMs and the chart signature start with the first release built after the upstream sync of December 2026. Earlier artifacts do not have them, and an earlier chart version does not verify.

The fork does not publish binaries as release assets, so there are no binary signatures or SBOMs: the binaries ship inside the images, and the image SBOM lists the Go modules compiled into them.

Releases are signed by `https://github.com/tinkerbell-community/tinkerbell/.github/workflows/ci.yaml@refs/tags/<version>`. Builds of `main` are signed by `https://github.com/tinkerbell-community/tinkerbell/.github/workflows/ci.yaml@refs/heads/main`. Check the identity that matches what you deploy: a `main` build does not verify as a release.

Requirements:

- [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) v3 or later. cosign v2.6 and later also work with `--new-bundle-format`.
- `docker buildx`, to read the image SBOMs.
- Flux v2.8.0 or later, to verify the chart from Flux.

The examples use:

```sh
VERSION=v0.29.0  # the release to check, for example the first release with signed charts
```

## Container images

```sh
cosign verify "ghcr.io/tinkerbell-community/tinkerbell:${VERSION}" \
  --certificate-identity "https://github.com/tinkerbell-community/tinkerbell/.github/workflows/ci.yaml@refs/tags/${VERSION}" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

The same works for `ghcr.io/tinkerbell-community/tink-agent` and for the embedded variant, `ghcr.io/tinkerbell-community/tinkerbell:${VERSION}-embedded`. The signature covers the multi-platform index, so verify and deploy the index digest rather than a platform manifest digest.

Deploy the digest you verified, not the tag: a tag can move after you check it. `cosign verify` prints the digest it checked:

```sh
DIGEST=$(cosign verify "ghcr.io/tinkerbell-community/tinkerbell:${VERSION}" \
  --certificate-identity "https://github.com/tinkerbell-community/tinkerbell/.github/workflows/ci.yaml@refs/tags/${VERSION}" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  | jq -r '.[0].critical.image."docker-manifest-digest"')
echo "ghcr.io/tinkerbell-community/tinkerbell@${DIGEST}"
```

### Image SBOMs

Read the SBOM from the index digest you verified, so it belongs to that image. The SBOM hangs off the index, so a platform manifest digest doesn't reach it: the command then prints `{}`. `cosign verify` on a tag prints the index digest.

```sh
docker buildx imagetools inspect "ghcr.io/tinkerbell-community/tinkerbell@${DIGEST}" --format '{{ json .SBOM }}'
```

The output holds one SPDX document per platform. `cosign verify-attestation` does not see these SBOMs: BuildKit references them from the image index, which the image signature covers.

### `:latest` and mainline builds

`:latest` moves between mainline and release builds, so its signer is either `ci.yaml` at `refs/heads/main` or `ci.yaml` at `refs/tags/vX.Y.Z`:

```sh
cosign verify ghcr.io/tinkerbell-community/tinkerbell:latest \
  --certificate-identity-regexp '^https://github\.com/tinkerbell-community/tinkerbell/\.github/workflows/ci\.yaml@refs/(heads/main|tags/v[^/]+)$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

Mainline images are also tagged `sha-<short-commit-hash>`. Verify those with `--certificate-identity "https://github.com/tinkerbell-community/tinkerbell/.github/workflows/ci.yaml@refs/heads/main"`. The mainline Helm chart is tagged `vX.Y.(Z+1)-g<short-commit-hash>`, as described in [Releasing](../RELEASING.md#mainline-releases).

Mainline builds reuse CI build caches, which release builds skip. In production, deploy a release and pin its identity.

## Helm chart

```sh
cosign verify "ghcr.io/tinkerbell-community/charts/tinkerbell:${VERSION}" \
  --certificate-identity "https://github.com/tinkerbell-community/tinkerbell/.github/workflows/ci.yaml@refs/tags/${VERSION}" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

With Flux:

```yaml
apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata:
  name: tinkerbell
  namespace: tinkerbell
spec:
  interval: 1h
  url: oci://ghcr.io/tinkerbell-community/charts/tinkerbell
  ref:
    tag: v0.29.0
  layerSelector:
    mediaType: application/vnd.cncf.helm.chart.content.v1.tar+gzip
    operation: copy
  verify:
    provider: cosign
    matchOIDCIdentity:
      - issuer: ^https://token\.actions\.githubusercontent\.com$
        subject: ^https://github\.com/tinkerbell-community/tinkerbell/\.github/workflows/ci\.yaml@refs/tags/v0\.29\.0$
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata:
  name: tinkerbell
  namespace: tinkerbell
spec:
  interval: 1h
  chartRef:
    kind: OCIRepository
    name: tinkerbell
```

Update `ref.tag` and `subject` together on upgrades. A `subject` ending in `refs/tags/v.+$` works with `ref.semver`, but then accepts an older signed chart retagged as a newer version.

Flux `verify` checks only the chart, not the images the chart deploys. Verify those as shown in [Container images](#container-images).
