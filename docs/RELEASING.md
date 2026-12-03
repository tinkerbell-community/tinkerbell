# Releasing

## Process

This repo has two Go modules, the top level module and the `api` module. The top level module is for the Tinkerbell and Agent binaries. The `api` module is for the API definitions.
The top level module is versioned as `vX.Y.Z`. The `api` module is versioned as `api/vX.Y.Z`. Both version tags are created using the `./script/tag-release.sh` script.

A `vX.Y.Z` tag must be the highest semver tag on its commit: prereleases such as `vX.Y.Z-rc.1` count, `api/vX.Y.Z` doesn't. CI refuses to publish a tag that breaks the rule ([`script/publish-version.sh`](../script/publish-version.sh)). Unlike upstream, the fork does not require the tagged commit to be on `main`: releases are also cut from the line of work that is ahead of `main`.

For version vX.Y.Z:

1. Create the annotated tag
   > NOTE: To use your GPG signature when pushing the tag, use `SIGN_TAG=1 ./script/tag-release.sh v0.x.y` instead.
   > Set `ALLOW_NON_MAIN=1` to tag a commit that is not on `main`.
   - `./script/tag-release.sh v0.x.y`
1. Push the tags to the GitHub repository. This will automatically trigger the [CI workflow](https://github.com/tinkerbell-community/tinkerbell/actions/workflows/ci.yaml) (`.github/workflows/ci.yaml`), which validates, builds with GoReleaser, publishes and signs the images and publishes and signs the Helm chart.
   > NOTE: `origin` should be the name of the remote pointing to `github.com/tinkerbell-community/tinkerbell`
   - `git push origin v0.x.y`
   - `git push origin api/v0.x.y`
1. Review the artifacts on the [GitHub Packages page](https://github.com/orgs/tinkerbell-community/packages?repo_name=tinkerbell) and create the GitHub release.

> [!NOTE]  
> The `api` module tag does not run a release. It only creates a tag in the repository.

### Permissions

Releasing requires a particular set of permissions.

- Tag push access to the GitHub repository

### Cadence

There are 2 types of releases: (1) Git tagged releases and (2) mainline releases. Both types of releases publish container images and Helm chart images to the GitHub Container Registry (ghcr.io/tinkerbell-community). They can be found at the [GitHub Packages page](https://github.com/orgs/tinkerbell-community/packages?repo_name=tinkerbell).

#### Git tagged releases

Git tagged releases are releases that have a corresponding Git tag (vX.Y.Z). Run `git tag` to see the list of Git tags or view them on the [GitHub tags page](https://github.com/tinkerbell-community/tinkerbell/tags). Git tagged releases are made at the discretion of the maintainers. Generally, if there is a major bug fix then a new Git tagged release will be made.
If there are no major bug fixes, releases are generally made when a maintainer deems enough fixes and/or features have accumulated.

In a Git tagged release, at a minimum, the following artifacts are created along with a Git tag:

- [Tinkerbell container image](https://github.com/tinkerbell-community/tinkerbell/pkgs/container/tinkerbell), tagged `vX.Y.Z` and `latest`, and its embedded variant tagged `vX.Y.Z-embedded` and `latest-embedded`
- [Tinkerbell Agent container image](https://github.com/tinkerbell-community/tinkerbell/pkgs/container/tink-agent)
- [Tinkerbell Helm chart OCI image](https://github.com/tinkerbell-community/tinkerbell/pkgs/container/charts%2Ftinkerbell)

All of them are signed. See [Verifying release artifacts](technical/VERIFYING_ARTIFACTS.md).

#### Mainline releases

Mainline releases are releases that do not have a corresponding Git tag. The tagging that occurs is only container image and Helm chart image tagging. They are made automatically on each merge to main. The Helm chart tag format is `vX.Y.(Z+1)-g<short-commit-hash>`. For example, if the latest Git tagged release is `v0.21.0` and the commit hash of the merge to main is `0f5c5863`, then the Helm chart tag will be `v0.21.1-g0f5c5863`. The `g` prefix, as in `git describe`, keeps the version valid SemVer when the hash is all digits with a leading zero. The images are tagged `latest` and `sha-<short-commit-hash>` (`latest-embedded` and `embedded-sha-<short-commit-hash>` for the embedded image).

A merge to main of a commit that already carries a release tag publishes nothing: the run of that tag publishes it, so a main build cannot replace a release's artifacts with ones signed as a main build.

In a mainline release, at a minimum, the following artifacts are created:

- [Tinkerbell container image](https://github.com/tinkerbell-community/tinkerbell/pkgs/container/tinkerbell)
- [Tinkerbell Agent container image](https://github.com/tinkerbell-community/tinkerbell/pkgs/container/tink-agent)
- [Tinkerbell Helm chart OCI image](https://github.com/tinkerbell-community/tinkerbell/pkgs/container/charts%2Ftinkerbell)
