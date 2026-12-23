# GitHub Actions for fmlocal

The Test workflow checks proposed changes and commits on main. The Release workflow plans a version, then runs the same tests before building archives and a container image. The [release guide](../development/release.md) covers version selection and artifact verification.

## Entry point for other repositories

An external scheduler can dispatch [Release](../../.github/workflows/release.yml) with Actions write access to this repository. The request uses workflow_dispatch on main. The scheduler selects a mode and receives a run ID. No cron trigger runs in this repository.

| Mode | Behavior |
| --- | --- |
| check | Compare main with the previous stable release. A candidate includes the next patch version. The workflow skips testing, building and publishing. |
| weekly | Apply the same rules and publish a qualifying patch. If main advances during the build, publication is skipped. |

After a successful run, read result.json from the release-result-1 artifact, replacing 1 with the attempt number on reruns. The file records mode, sha, previous, version, decision, reason and url. Check decision before treating version as a published release. The workflow keeps this artifact for 14 days.

## Workflows inside this repository

```mermaid
flowchart TD
    change["Pull request or push to main"] --> tests["test.yaml"]
    request["Dispatch on main or new version tag"] --> release["release.yml"]
    release --> plan["plan.yml"]
    plan -->|"candidate outside check mode"| tests
    tests -->|"release run only"| build["Build and verify archives and OCI image"]
    build --> ship["Publish GitHub Release and GHCR image"]
    plan -->|"preview, manual or skipped"| result["result.json"]
    ship --> result
```

### Pull requests and pushes

[Test](../../.github/workflows/test.yaml) runs two required checks on Ubuntu. Unit Tests runs the short Go suite under internal. E2E Tests runs the Go suite under test/e2e. Each check requires a passing Go test in its log. See [Running tests locally](../development/testing.md) for local prerequisites.

[Renovate](../../renovate.json) opens dependency PRs, including patch updates to github.com/moepig/flexi. Those PRs run the same checks. Publishing flexi does not directly publish fmlocal.

### Release jobs

Release calls [Release plan](https://github.com/moepig/release-workflows/blob/main/.github/workflows/plan.yml) and [Release publish](https://github.com/moepig/release-workflows/blob/main/.github/workflows/publish.yml) from moepig/release-workflows at a pinned commit. Maintainers can also dispatch Release from the Actions tab or push a new version tag. Human accounts can select patch, minor or major on main. The tag path validates the version and checks that the target belongs to the history of main.

The [planner](https://github.com/moepig/release-workflows/blob/main/plan.py) inspects the full diff since the highest stable GitHub Release. The [impact check](https://github.com/moepig/release-workflows/blob/main/impact.py) compares the modules selected by cmd/fmlocal for Linux and macOS on amd64 and arm64, the Go toolchain and the pinned base image in [Dockerfile.goreleaser](../../Dockerfile.goreleaser). A dependency update that leaves the distribution unchanged is skipped. Source changes or changes that cannot be classified require manual review.

Release calls Test locally before the shared build runs with read-only repository access. The publish job uses this repository's contents and packages write permissions. It updates latest after verifying the newest stable release. If this step fails, check the digest in the published release before restoring the alias manually.
