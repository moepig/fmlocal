# Releasing fmlocal

[Release](../../.github/workflows/release.yml) publishes archives to GitHub Releases and a multi-platform image to GHCR. See [GitHub Actions](../ci/README.md) for the external dispatch interface, internal workflow calls and required checks.

## Select a version

Run a preview from the repository root to inspect the current main branch without publishing.

```bash
gh workflow run release.yml --ref main -f mode=check
```

Review the SHA, decision and proposed version in the run summary. The previous field in result.json identifies the baseline, the highest stable version with a published GitHub Release. A preview does not reserve the version or commit for a later run.

| Goal | Action |
| --- | --- |
| Publish only eligible dependency updates | Choose weekly on main. A candidate advances the patch version. |
| Release a fix, feature or breaking change | Review the entire diff from the previous stable release. As a human maintainer, choose patch, minor or major on main. |
| Publish a first release or an explicit version | Push a new version tag on a tested commit in the history of main. A tag such as v1.2.3-rc.1 produces a prerelease. |

The [tag helper](../../tools/release.sh) accepts a stable version without the v prefix and immediately tags the current HEAD and pushes that tag. Check the branch, commit and existing releases before using it.

## Verify the distribution

1. Match the source commit in the GitHub Release to the run SHA and Git tag.
2. Verify the four tar.gz archives against checksums.txt. The archives cover Linux and macOS on amd64 and arm64. The binary embeds the version without the v prefix.
3. Check that the versioned image at ghcr.io/moepig/fmlocal contains linux/amd64 and linux/arm64. For v1.2.3 the image tag is 1.2.3. Compare the manifest digest with the corresponding entry in digests.txt.
4. For the newest stable release, check that latest resolves to the same digest. Prereleases leave latest unchanged.

## Build and recovery

After tests pass, Release creates or verifies the version tag. [GoReleaser](../../.goreleaser.yaml) builds the archives and uses [Dockerfile.goreleaser](../../Dockerfile.goreleaser) to publish the image for both Linux architectures. It pushes the image tags before creating the GitHub Release.

If a run fails after tagging, check GHCR, including latest, even if the GitHub Release is missing. Match the tag SHA, image digests in the build log, draft and existing attachments. Complete missing steps manually. Stop on any mismatch and preserve published version tags.
