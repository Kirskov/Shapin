# Shapin

[![Go 1.27.4](https://img.shields.io/badge/Go-1.27.4-00ADD8?logo=go)](https://go.dev/doc/go1.27)
[![Go Reference](https://pkg.go.dev/badge/github.com/Kirskov/Shapin.svg)](https://pkg.go.dev/github.com/Kirskov/Shapin)
[![OpenSSF Baseline](https://www.bestpractices.dev/projects/12470/baseline)](https://www.bestpractices.dev/projects/12470)
[![OpenSSF Best Practices](https://www.bestpractices.dev/projects/12470/badge)](https://www.bestpractices.dev/projects/12470)
[![OpenSSF Scorecard](https://api.securityscorecards.dev/projects/github.com/Kirskov/Shapin/badge)](https://securityscorecards.dev/viewer/?uri=github.com/Kirskov/Shapin)

Pin floating tags in CI workflow files to immutable SHAs, making your pipelines reproducible and immune to tag mutation attacks.

## Quick start

```sh
# Install
curl -fsSL https://raw.githubusercontent.com/Kirskov/Shapin/e8a95171f967cd9ece1a8e10135c42e90daa6fba/install.sh | sh

# Preview what would be pinned (dry run, no files written)
shapin --path ./myproject

# Apply the changes
shapin --path ./myproject --dry-run=false
```

For GitHub Actions, a token is strongly recommended (anonymous GitHub API access is limited to 60 requests/hour):

```sh
shapin --path ./myproject --github-token ghp_xxx --dry-run=false
```

## Documentation

| Guide | Contents |
|---|---|
| [Installation](docs/installation.md) | One-liner, manual download, Docker, verifying signatures and SLSA provenance, building from source |
| [Usage](docs/usage.md) | Command examples, upgrading pinned refs, flags, output formats (JSON, SARIF), config file |
| [Updating pinned refs](docs/updates.md) | Opt-in updates of pinned refs and images to newer tags: `patch`/`minor`/`major` levels, cooldown, excluded dependencies, `--fail-on-update` in CI |
| [CI integration](docs/ci.md) | `--check` mode and exit codes, GitHub Action, pre-commit hooks |
| [Providers](docs/providers.md) | Supported files and what is pinned for GitHub Actions, GitLab CI, Forgejo, Gitea, CircleCI, Bitbucket, Woodpecker, Dockerfile, Compose, Terraform |
| [Custom files and patterns](docs/custom-patterns.md) | Scan your own files and pin images found by your own regexes |
| [Tokens and rate limits](docs/tokens.md) | When a token is needed, and where each token is sent |
| [Private registries](docs/private-registries.md) | `--registry-auth` and the rules on where credentials go |
| [Limitations](docs/limitations.md) | What Shapin cannot pin |
| [Dependencies](docs/dependencies.md) | How dependencies are selected and tracked |

Project: [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md) · [Governance](MAINTAINERS.md) · [Architecture](ARCHITECTURE.md)

## What it does

| Reference type | Before | After |
|---|---|---|
| GitHub Action | `uses: actions/checkout@v4` | `uses: actions/checkout@abc1234... # v4` |
| Forgejo Action | `uses: actions/checkout@v1` | `uses: actions/checkout@abc1234... # v1` |
| Gitea Action | `uses: actions/checkout@v4` | `uses: actions/checkout@abc1234... # v4` |
| Docker image (`image:`) | `image: maildev/maildev:2.2.1` | `image: maildev/maildev@sha256:180ef5... # maildev/maildev:2.2.1` |
| Docker image (`image: name:`) | `image:`<br>&nbsp;&nbsp;`name: maildev/maildev:2.2.1` | `image:`<br>&nbsp;&nbsp;`name: maildev/maildev@sha256:180ef5... # maildev/maildev:2.2.1` |
| Dockerfile `FROM` | `FROM golang:1.27.4-alpine AS builder` | `# golang:1.27.4-alpine`<br>`FROM golang@sha256:70bd7d... AS builder` |
| Terraform Git module | `source = "git::https://github.com/org/mod.git?ref=v1.2.0"` | `source = "git::https://github.com/org/mod.git?ref=abc1234..." # v1.2.0` |
| GitLab component ref | `component: gitlab.com/group/proj/name@v1.0.0` | `component: gitlab.com/group/proj/name@abc1234... # v1.0.0` |
| GitLab `image:tag` variable | `TRIVY_TAG: aquasec/trivy:0.69.3` | `TRIVY_TAG: aquasec/trivy@sha256:eafae... # aquasec/trivy:0.69.3` |
| GitLab bare version variable | `TF_VERSION: "1.14.8"` | `TF_DIGEST: "sha256:6bbb82... # hashicorp/terraform:1.14.8"` |
| GitLab trigger input | `TF_VERSION: "1.14.8"` (under `inputs:`) | `TF_DIGEST: "sha256:6bbb82... # hashicorp/terraform:1.14.8"` |
| GitLab dependency proxy | `image: ${CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX}/node:24.13.0` | `image: node@sha256:cd6fb7... # node:24.13.0` |
| GitLab `services:` (bare) | `- postgres:15` | `- postgres@sha256:abc123... # postgres:15` |
| GitLab `services:` (map) | `- name: redis:7` | `- name: redis@sha256:def456... # redis:7` |

Already-pinned refs and digests are left untouched, unless you opt in to moving them to newer releases with `--update` (see [Updating pinned refs](docs/updates.md)). They are still checked against their tag on every run:

- **A Git release tag that moved** (`# v4.2.2` now on another commit) is a warning: someone rewrote a release.
- **An image tag on a new digest** (`node:20.11.1` rebuilt on new base layers) is a notice: the pinned digest still works, and `--update` moves to the new one.
- **Series tags** (`v4`, `node:20`, `python:slim`) move by design and are not checked. When pinning one, Shapin records the release it points to (`# v4.2.2`) if the repository has one. To forbid them in CI, add [`--fail-on-alias`](docs/ci.md#require-release-tags).
- **`latest`** prints a warning.

See [Providers](docs/providers.md) for every supported file and reference type.

## In CI

Fail a pull request that adds an unpinned ref, with the GitHub Action:

```yaml
- uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1

- uses: Kirskov/Shapin@dac0f19cdaefeaf16e5765ee472a34ad62964d3f # v1.13.1
```

or locally, before each commit, with [pre-commit](docs/ci.md#pre-commit). See [CI integration](docs/ci.md) for `--check`, SARIF annotations, and Docker-based setups.

## Support

Only the **latest release** is actively supported. When a new version is published, the previous release is no longer maintained.

| Type | Included |
|---|---|
| Security vulnerability fixes | Yes — latest release only |
| Bug fixes | Yes — latest release only |
| Backports to older releases | No |

**A release stops receiving security updates as soon as a newer version is published.** Users should upgrade to the latest release to remain protected.

For bug reports open a [GitHub Issue](https://github.com/Kirskov/Shapin/issues). For security vulnerabilities follow the [private disclosure process](SECURITY.md). There is no formal LTS program — upgrading is straightforward as Shapin is a single self-contained binary.
