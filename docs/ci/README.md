# GitHub Actions for fmlocal

The Test workflow checks proposed changes and commits on main. The Release workflow plans a version, then runs the same tests before building archives and a container image. The [release guide](../development/release.md) covers version selection and artifact verification.

## Entry point for other repositories

An external scheduler can dispatch [Release](../../.github/workflows/release.yml) with Actions write access to this repository. The request uses workflow_dispatch on main. The scheduler selects a mode and receives a run ID. No cron trigger runs in this repository.

| Mode | Behavior |
| --- | --- |
| check | Compare main with the previous stable release. A candidate includes the next patch version. Tests, tagging and publication are skipped. |
| weekly | Apply the same rules and publish a qualifying patch. If main advances before tagging, publication is skipped. |

After a successful run, read result.json from the release-result-1 artifact, replacing 1 with the attempt number on reruns. The file records mode, sha, previous, version, decision, reason and url. Check decision before treating version as a published release. The workflow keeps this artifact for 14 days.

## Workflows inside this repository

```mermaid
flowchart TD
    change["Pull request or push to main"] --> tests["test.yml"]
    request["Dispatch on main or new version tag"] --> release["release.yml"]
    release --> plan["Plan the release"]
    plan -->|"candidate outside check mode"| tests
    tests -->|"release run only"| tag["Create or verify the version tag"]
    tag --> publish["release-publish.yml"]
    publish --> ship["GoReleaser publishes images and archives"]
    plan -->|"preview, manual or skipped"| result["result.json"]
    ship --> result
```

### Pull requests and pushes

[Test](../../.github/workflows/test.yml) runs two required checks on Ubuntu. Unit Tests runs the release script tests and the short Go suite under internal. E2E Tests runs the Go suite under test/e2e. Each check requires a passing Go test in its log. See [Running tests locally](../development/testing.md) for local prerequisites.

[Renovate](../../renovate.json) opens dependency PRs, including patch updates to github.com/moepig/flexi. Those PRs run the same checks. Publishing flexi does not directly publish fmlocal.

### Release jobs

The plan job validates the request and selects a version. Release runs Test for a candidate outside check mode, checks the release history again, then creates a tag on the tested commit or verifies the tag from the push event. Maintainers can dispatch patch, minor or major on main. A manually pushed version tag must point to a commit on main.

The [planner](../../.github/release/plan.py) inspects the full diff since the highest stable GitHub Release. The [dependency check](../../.github/release/impact.py) compares requirements and toolchain versions in go.mod and the pinned base image in [Dockerfile.goreleaser](../../Dockerfile.goreleaser). Compatible updates to indirect and test dependencies also qualify. A change to go.sum alone is skipped. Source changes and incompatible or unclassified updates require manual review.

The planner ignores the root Dockerfile and compose.yaml used for local development. If only those files change, it skips publication. Otherwise, it evaluates the remaining changes.

[Release publish](../../.github/workflows/release-publish.yml) checks out the verified tag. GoReleaser uses the repository's contents and packages write permissions to publish the image to GHCR and the archives, checksums.txt and digests.txt to GitHub Releases. Only the newest stable version updates latest. See [recovery](../development/release.md#build-and-recovery) if publication stops.
