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

## Table of contents

- [Quick start](#quick-start)
- [What it does](#what-it-does)
- [Supported files](#supported-files)
- [Installation](#installation)
  - [One-liner](#one-liner-linux--macos)
  - [Manual](#manual)
  - [Docker](#docker)
  - [Verify release integrity](#verify-release-integrity)
  - [Build from source](#build-from-source)
  - [pre-commit](#pre-commit)
- [Usage](#usage)
- [Upgrading pinned refs](#upgrading-pinned-refs)
- [Flags](#flags)
- [CI check mode](#ci-check-mode)
  - [GitHub Action](#github-action)
- [Output formats](#output-formats)
- [Config file](#config-file)
  - [Custom files and patterns](#custom-files-and-patterns)
- [Providers](#providers)
  - [GitHub Actions](#github-actions)
  - [GitLab CI](#gitlab-ci)
  - [Forgejo Actions](#forgejo-actions)
  - [CircleCI](#circleci)
  - [Bitbucket Pipelines](#bitbucket-pipelines)
  - [Woodpecker CI](#woodpecker-ci)
  - [Dockerfile](#dockerfile)
  - [Docker Compose](#docker-compose)
  - [Terraform](#terraform)
- [When do you need a token?](#when-do-you-need-a-token)
- [Rate limiting](#rate-limiting)
- [What it can't do](#what-it-cant-do)
- [Dependencies](#dependencies)
- [Support](#support)
- [Architecture](ARCHITECTURE.md)
- [Contributing](CONTRIBUTING.md)
- [Security](SECURITY.md)
- [Governance](MAINTAINERS.md)

## What it does

| Reference type | Before | After |
|---|---|---|
| GitHub Action | `uses: actions/checkout@v4` | `uses: actions/checkout@abc1234... # v4` |
| Forgejo Action | `uses: actions/checkout@v1` | `uses: actions/checkout@abc1234... # v1` |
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

Already-pinned refs and digests are left untouched. Every provider checks pinned SHAs against their current tag — a warning is printed if the tag has been moved to a different commit (drift detection). Using `latest` as a tag also prints a warning.

## Supported files

The tool scans recursively under `--path`, skipping `node_modules`, `.git`, `vendor`, `dist`, and `.terraform`.

- **GitHub Actions**:
  - Any `.yml`/`.yaml` file inside `.github/workflows/` (and subdirectories)
  - Action metadata files `action.yml` / `action.yaml` at any depth — composite actions (`runs.steps[].uses`) at the root, in `.github/actions/`, or in the subdirectories of an action repository. Files under `.forgejo/` are skipped, since their `uses:` refer to Forgejo actions
- **GitLab CI**:
  - `.gitlab-ci.yml` / `.gitlab-ci.yaml` / `.gitlab-ci-*.yml` at any depth (supports monorepos where each subdirectory is its own project)
  - Any `.yml`/`.yaml` file inside `.gitlab/` and its subdirectories, at any depth
- **CircleCI**: `.circleci/config.yml` / `.circleci/config.yaml`
- **Bitbucket Pipelines**: `bitbucket-pipelines.yml` / `bitbucket-pipelines.yaml`
- **Forgejo Actions**: any `.yml`/`.yaml` file inside `.forgejo/workflows/` (and subdirectories)
- **Woodpecker CI**:
  - `.woodpecker.yml` / `.woodpecker.yaml` at the root
  - Any `.yml`/`.yaml` file inside `.woodpecker/` and its subdirectories
- **Dockerfiles**: `Dockerfile`, `Dockerfile.*`, `*.dockerfile`, `*.Dockerfile` (at any depth) — pins `FROM image:tag` lines
- **Docker Compose**: `docker-compose.yml`, `docker-compose.yaml`, `docker-compose.*.yml`, `compose.yml`, `compose.yaml`
- **Terraform**: any `*.tf` file (at any depth) — pins Git module `source` refs

## Installation

### One-liner (Linux / macOS)

```sh
curl -fsSL https://raw.githubusercontent.com/Kirskov/Shapin/e8a95171f967cd9ece1a8e10135c42e90daa6fba/install.sh | sh
```

The script URL is pinned to a commit SHA so the install script itself cannot be tampered with. Supports Ubuntu, Debian, Kali, Arch, Alpine, Red Hat, Fedora, and macOS. The script will automatically detect your OS and architecture, download the correct binary, and install it to `/usr/local/bin`.

If you hit GitHub API rate limits (common on shared corporate networks), pass a [personal access token](https://github.com/settings/tokens) with the `public_repo` scope:

```sh
curl -fsSL https://raw.githubusercontent.com/Kirskov/Shapin/e8a95171f967cd9ece1a8e10135c42e90daa6fba/install.sh | GITHUB_TOKEN=ghp_xxx sh
```

To install a specific version, use the [Manual](#manual) method below.

### Manual

All releases are [immutable](https://docs.github.com/en/repositories/releasing-projects-on-github/managing-releases-in-a-repository#immutable-releases) — the Git tag, commit SHA, and release assets are locked and cannot be modified or deleted after publication.

Download the binary for your platform from the [releases page](https://github.com/Kirskov/Shapin/releases), verify the signature, and move it to your PATH:

```sh
# Example for Linux amd64
curl -fsSL https://github.com/Kirskov/Shapin/releases/download/v1.9.0/shapin-v1.9.0-linux-amd64 -o shapin
curl -fsSL https://github.com/Kirskov/Shapin/releases/download/v1.9.0/shapin-v1.9.0-linux-amd64.sigstore.json -o shapin.sigstore.json
cosign verify-blob shapin \
  --bundle shapin.sigstore.json \
  --certificate-identity "https://github.com/Kirskov/Shapin/.github/workflows/release.yml@refs/tags/v1.9.0" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com"
chmod +x shapin
sudo mv shapin /usr/local/bin/
```

### Docker

Images are published to GHCR and available for `linux/amd64` and `linux/arm64`. Always reference by digest, not tag:

```sh
docker run --rm -v $(pwd):/repo ghcr.io/kirskov/shapin@sha256:2ce2e2c75345fd4dc46a61068d6ef3ce24e5af5e33996f5518f200551122ae0c # v1.9.0 --path /repo
```

Apply changes (disable dry-run):

```sh
docker run --rm -v $(pwd):/repo ghcr.io/kirskov/shapin@sha256:2ce2e2c75345fd4dc46a61068d6ef3ce24e5af5e33996f5518f200551122ae0c # v1.9.0 --path /repo --dry-run=false
```

With API tokens:

```sh
docker run --rm \
  -v $(pwd):/repo \
  -e GITHUB_TOKEN=ghp_xxx \
  -e GITLAB_TOKEN=glpat_xxx \
  ghcr.io/kirskov/shapin@sha256:2ce2e2c75345fd4dc46a61068d6ef3ce24e5af5e33996f5518f200551122ae0c # v1.9.0 --path /repo
```

The digest for each release is listed on the [releases page](https://github.com/Kirskov/Shapin/releases). Update the digest when upgrading to a new version.

#### Verify the image signature

Images are signed with [cosign](https://github.com/sigstore/cosign) keyless signing via GitHub Actions OIDC. Verify before running:

```sh
cosign verify \
  --certificate-identity "https://github.com/Kirskov/Shapin/.github/workflows/release.yml@refs/tags/v1.9.0" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
  ghcr.io/kirskov/shapin@sha256:2ce2e2c75345fd4dc46a61068d6ef3ce24e5af5e33996f5518f200551122ae0c # v1.9.0
```

### Verify release integrity

Every release asset can be verified using three independent mechanisms:

**1. Checksum verification** — a `checksums.txt` SHA-256 manifest is included in every release:

```sh
# Download the binary and checksum file
curl -fsSL https://github.com/Kirskov/Shapin/releases/download/v1.9.0/shapin-v1.9.0-linux-amd64 -o shapin-v1.9.0-linux-amd64
curl -fsSL https://github.com/Kirskov/Shapin/releases/download/v1.9.0/checksums.txt -o checksums.txt

# Verify (expected output: "shapin-v1.9.0-linux-amd64: OK")
sha256sum --ignore-missing -c checksums.txt
```

**2. cosign bundle signature** — each binary is signed with [cosign](https://github.com/sigstore/cosign) keyless signing via the Sigstore transparency log:

```sh
curl -fsSL https://github.com/Kirskov/Shapin/releases/download/v1.9.0/shapin-v1.9.0-linux-amd64 -o shapin
curl -fsSL https://github.com/Kirskov/Shapin/releases/download/v1.9.0/shapin-v1.9.0-linux-amd64.sigstore.json -o shapin.sigstore.json
cosign verify-blob shapin \
  --bundle shapin.sigstore.json \
  --certificate-identity "https://github.com/Kirskov/Shapin/.github/workflows/release.yml@refs/tags/v1.9.0" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com"
# Expected output: Verified OK
```

**3. SLSA provenance attestation** — build provenance is attested via the SLSA L3 generator and included in every release as `multiple.intoto.jsonl`:

```sh
curl -fsSL https://github.com/Kirskov/Shapin/releases/download/v1.9.0/multiple.intoto.jsonl -o multiple.intoto.jsonl
slsa-verifier verify-artifact shapin \
  --provenance-path multiple.intoto.jsonl \
  --source-uri github.com/Kirskov/Shapin \
  --source-tag v1.9.0
# Expected output: PASSED: SLSA verification passed
```

### Build from source

```sh
git clone https://github.com/Kirskov/Shapin.git
cd Shapin
go build -o shapin ./cmd/shapin
```

### pre-commit

Two [pre-commit](https://pre-commit.com) hooks are available. pre-commit builds Shapin from the pinned `rev` with Go (downloaded automatically if it is not installed).

```yaml
repos:
  - repo: https://github.com/Kirskov/Shapin
    rev: 4e59bb4753347c8c6b556dcfe2811c5e1161c13a # v1.9.0
    hooks:
      - id: shapin        # fail the commit if a ref is not pinned (--check)
      # - id: shapin-pin  # or pin in place; review and stage the changes, then commit again
```

The hooks run only when a file Shapin handles is staged, and scan the whole repository. They need network access to resolve refs; set `GITHUB_TOKEN` in your shell to avoid the anonymous GitHub rate limit. `pre-commit autoupdate --freeze` pins `rev` to a commit SHA.

## Usage

```sh
# Dry run — show what would change, write nothing (default)
shapin --path ./myproject

# Apply changes
shapin --path ./myproject --dry-run=false

# Only pin Docker images, leave refs alone
shapin --path ./myproject --pin-refs=false

# Only pin CI refs, leave images alone
shapin --path ./myproject --pin-images=false

# Exclude specific files (comma-separated globs)
shapin --path ./myproject --exclude ".github/workflows/generated.yml,*.skip.yml"

# Use a config file
shapin --config .shapin.json

# With API tokens (required to resolve unpinned action refs)
shapin --path ./myproject --github-token ghp_xxx --gitlab-token glpat_xxx

# Self-hosted GitLab instance
shapin --path ./myproject --gitlab-host https://gitlab.mycompany.com --gitlab-token glpat_xxx
```

## Upgrading pinned refs

To upgrade a pinned ref to a newer version, update it and rerun `shapin`.

**Action / component refs** — change the SHA back to the new tag:

```yaml
# before (pinned)
- uses: actions/checkout@abc1234... # v4
# edit to
- uses: actions/checkout@v5
```

**Version variables** — just set the new version directly in the `_DIGEST` key:

```yaml
# before (pinned)
TF_DIGEST: "sha256:6bbb82... # hashicorp/terraform:1.14.8"
# edit to
TF_DIGEST: "1.15.0"
```

Then rerun `shapin --path .` to resolve the new digest.

## Flags

| Flag | Default | Description |
|---|---|---|
| `--path` | `.` | Path to the project to scan |
| `--dry-run` | `true` | Show diff without writing files |
| `--check` | `false` | CI mode: never write files, exit `1` if any ref is unpinned, has drifted or cannot be verified |
| `--pin-refs` | `true` | Pin `uses:`, `component:` and Terraform module `?ref=` refs to SHAs |
| `--pin-images` | `true` | Pin Docker `image:` tags to digests |
| `--registry-auth` | `false` | Use the Docker CLI credentials for private registries (see [Private registries](#private-registries)); command line only |
| `--exclude` | — | Comma-separated glob patterns of files to skip |
| `--config` | `.shapin.json` | Path to config file |
| `--github-token` | `$GITHUB_TOKEN` | GitHub API token |
| `--gitlab-token` | `$GITLAB_TOKEN` | GitLab API token |
| `--gitlab-host` | `https://gitlab.com` | GitLab instance URL |
| `--forgejo-host` | `https://codeberg.org` | Forgejo instance URL |
| `--forgejo-token` | `$FORGEJO_TOKEN` | Forgejo API token |
| `--output` | — | Write output to a file instead of stdout |
| `--format` | `text` | Output format: `text`, `json`, or `sarif` |

Tokens can also be set via environment variables `GITHUB_TOKEN` and `GITLAB_TOKEN`.

Warnings (drift, branch refs, resolution failures) are always written to stderr, so they never pollute `--output` or piped output.

## CI check mode

`--check` turns Shapin into a CI gate: it never modifies files and exits with code `1` when the repository is not fully pinned, so a pull request that adds `uses: actions/checkout@v4` or `image: node:22` fails.

| Exit code | Meaning |
|---|---|
| `0` | Every ref is pinned and none has drifted |
| `1` | At least one ref would be pinned, a warning was reported (drift, `latest` tag, ref that cannot be resolved), a file could not be processed, or Shapin itself failed |

A warning fails the check on purpose: a ref that cannot be resolved (network error, missing tag) cannot be verified as pinned.

```yaml
- uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1

- name: Check that every ref is pinned
  env:
    GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}
  run: |
    docker run --rm -v "$PWD:/repo" -e GITHUB_TOKEN \
      ghcr.io/kirskov/shapin@sha256:2ce2e2c75345fd4dc46a61068d6ef3ce24e5af5e33996f5518f200551122ae0c \
      --path /repo --check
```

`--check` works with every output format: combine it with `--format sarif` to get annotations and a failing job in one run (upload the SARIF file in a step with `if: always()`).

### GitHub Action

The repository is also a GitHub Action. It builds Shapin from the action's own source, so pinning the action to a commit SHA pins the exact code that runs (no binary is downloaded). It uses `actions/setup-go`, which puts Go on the `PATH` for the following steps of the job.

```yaml
- uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1

- uses: Kirskov/Shapin@4e59bb4753347c8c6b556dcfe2811c5e1161c13a # v1.9.0
```

| Input | Default | Description |
|---|---|---|
| `mode` | `check` | `check`: never write, fail if a ref is unpinned, has drifted or cannot be verified. `dry-run`: print the changes without failing. `write`: pin the files in place. |
| `path` | `.` | Path to scan, relative to the workspace |
| `format` | `text` | `text`, `json` or `sarif` |
| `output` | | Write the report to this file instead of the log |
| `args` | | Extra flags, separated by spaces (e.g. `--pin-images=false`) |
| `github-token` | `${{ github.token }}` | Sent only to github.com |
| `gitlab-token` | | Sent only to `--gitlab-host` |
| `forgejo-token` | | Sent only to `--forgejo-host` |

Annotations and a failing job in one run:

```yaml
- uses: Kirskov/Shapin@4e59bb4753347c8c6b556dcfe2811c5e1161c13a # v1.9.0
  with:
    format: sarif
    output: shapin.sarif

- uses: github/codeql-action/upload-sarif@915412ff23e8b7659517e607487dbeae018f2934 # v4.39.5
  if: always()
  with:
    sarif_file: shapin.sarif
```

## Output formats

### JSON

```sh
shapin --path ./myproject --format json --output results.json
```

Outputs a JSON array of file changes, each with the file path and a list of old/new line pairs with their line numbers.

### SARIF

```sh
shapin --path ./myproject --format sarif --output results.sarif
```

Outputs [SARIF 2.1.0](https://docs.oasis-open.org/sarif/sarif/v2.1.0/sarif-v2.1.0.html) for upload to GitHub Code Scanning. Each result includes the file path and exact line number, so annotations appear inline in pull requests.

Upload example:

```yaml
- name: Run Shapin
  run: shapin --path . --format sarif --output shapin.sarif --dry-run=false

- name: Upload SARIF
  uses: github/codeql-action/upload-sarif@915412ff23e8b7659517e607487dbeae018f2934 # v4.39.5
  with:
    sarif_file: shapin.sarif
```

## Config file

All flags can be set in a `.shapin.json` file at the root of your project. CLI flags always take precedence over the config file. The default `.shapin.json` is optional, but a file passed explicitly with `--config` must exist — a missing file is an error.

```json
{
  "dry-run": false,
  "pin-refs": true,
  "pin-images": false,
  "github-token": "ghp_...",
  "gitlab-host": "https://gitlab.mycompany.com",
  "exclude": [
    ".github/workflows/generated.yml",
    ".gitlab/auto-*.yml"
  ]
}
```

### Custom files and patterns

Two `.shapin.json` settings extend what Shapin scans.

**`custom-files`** reads files outside the standard locations with a built-in format. `as` is one of `github`, `gitlab`, `forgejo`, `circleci`, `bitbucket`, `woodpecker`, `dockerfile`, `compose`, `terraform`.

```json
{
  "custom-files": [
    { "glob": "ci/**/*.yml", "as": "github" },
    { "glob": "deploy/**/*.yaml", "as": "compose" },
    { "glob": "docker/*.df", "as": "dockerfile" }
  ]
}
```

**`custom-patterns`** pins images found by your own regular expressions, in any file: Makefiles, `.env` files, shell scripts, Helm values… The regex must capture the image in a named group `(?P<image>...)`. The captured image is pinned as `name:tag@sha256:…`: Docker accepts this reference everywhere, it needs no comment (not every file format has one), and the tag stays readable.

```json
{
  "custom-patterns": [
    { "files": "Makefile", "image": "(?m)^IMAGE \\?= (?P<image>\\S+)$" },
    { "files": "*.env", "image": "(?m)^[A-Z_]*IMAGE=(?P<image>\\S+)$" },
    { "files": "scripts/*.sh", "image": "docker pull (?P<image>\\S+)" }
  ]
}
```

```diff
-IMAGE ?= alpine:3.20
+IMAGE ?= alpine:3.20@sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc
```

Notes:

- **Globs** are relative to `--path`. `*` stays within a directory, `**` spans any number of directories, and a glob without `/` (`Makefile`, `*.env`) matches the file name at any depth.
- **Keep regexes narrow:** anchor them on a variable name or a command (`IMAGE=`, `docker pull`), not on free text. A loose pattern such as `docker run .*(?P<image>\S+:\S+)` also captures values like `--name app:x`.
- **Regexes** use [Go syntax](https://pkg.go.dev/regexp/syntax) (RE2, linear time). In JSON, backslashes are doubled. Add `(?m)` to make `^` and `$` match at line boundaries.
- **What gets pinned:** a captured value must be a valid image reference (`name:tag`, lowercase repository, optional `host:port/`). Values containing a variable (`$VAR`, `${VAR}`) are skipped. A missing tag or `latest` produces a warning.
- **Drift:** an already pinned `name:tag@sha256:…` is checked against the registry; a drifted digest produces a warning, as for other images.
- **Precedence:** `custom-files` and `custom-patterns` take precedence over the built-in formats, and a file is handled by a single provider. A custom pattern on `docker-compose.yml` therefore replaces the Compose provider for that file.
- **Options:** custom patterns follow `--pin-images`. `custom-files` follow the options of their format. `--registry-auth` applies to both.
- **pre-commit:** the hooks only run when a standard file is staged. For your custom files, override `files` in your `.pre-commit-config.yaml`.

## Providers

### GitHub Actions

Pins `uses: owner/repo@tag` refs to their commit SHA. Works anonymously, but `--github-token` is strongly recommended: anonymous GitHub API access is limited to 60 requests/hour per IP.

```yaml
- uses: actions/checkout@v4
# → - uses: actions/checkout@abc1234... # v4
```

Already-pinned refs (`@sha # tag`) are checked for drift — a warning is printed if the tag has been moved to a different commit.

`slsa-framework/slsa-github-generator` is intentionally left on its tag: it must be referenced as `@vX.Y.Z` and fails when pinned to a SHA (OpenSSF Scorecard exempts it for the same reason).

**Branch ref warning:**
If a ref points to a well-known branch name (`main`, `master`, `develop`, `development`) or a common branch prefix (`feat/`, `fix/`, `bug/`, `hotfix/`, `feature/`, `bugfix/`, `release/`), a red warning is printed — the pinned SHA will become stale as the branch moves forward. Use a tag instead.

---

### GitLab CI

Scans `.gitlab-ci.yml`, `.gitlab-ci.yaml`, `.gitlab-ci-*.yml`, and any `.yml`/`.yaml` inside `.gitlab/` — at any directory depth, supporting monorepos where each subdirectory is its own project.

#### Component refs

Component refs (`component: path@tag`) are pinned to their commit SHA using the GitLab tags API — no token required for public components.

```yaml
include:
  - component: gitlab.com/my-group/my-catalogue/deploy@2.1.4
    # → component: gitlab.com/my-group/my-catalogue/deploy@abc1234... # 2.1.4
```

Projects in subgroups are supported (`gitlab.com/group/subgroup/project/component@tag`), as are tags containing `/`.

The predefined variables `$CI_SERVER_FQDN` and `$CI_SERVER_HOST` are automatically substituted with `--gitlab-host` (default: `gitlab.com`):

```yaml
component: $CI_SERVER_FQDN/components/sast/sast@3.4.0
# → component: $CI_SERVER_FQDN/components/sast/sast@0a29cf... # 3.4.0
```

Other `$VARIABLE` prefixes (e.g. `$SPLIT_GLOBAL_COMPONENT_ROOT`) cannot be resolved and are left untouched.

For **private components**, pass `--gitlab-token`. Without it a warning is printed:
```
warn: GitLab component .../private-comp@v1.0.0: HTTP 404 — try --gitlab-token if this is a private component
```

**Branch ref warning:**
Same as GitHub Actions — if the component ref is a well-known branch name, a red warning is printed.

#### Version inputs

Two patterns are detected at any nesting level across the entire file:

**1. `image:tag` values** — keys containing `TAG` with a full `image:tag` value:

```yaml
SCANNER_TAG: myregistry.com/custom-scanner:1.2.3
# → SCANNER_TAG: myregistry.com/custom-scanner@sha256:... # myregistry.com/custom-scanner:1.2.3
```

**2. Bare version values** — keys ending or starting with `_VERSION`, `_TAG`, or `_DIGEST` whose stem matches a built-in or user-supplied image mapping. The key is renamed to use `_DIGEST`:

```yaml
TF_VERSION: '1.13.5'     # → TF_DIGEST: 'sha256:...' # hashicorp/terraform:1.13.5
VERSION_TF: '1.13.5'     # → DIGEST_TF: 'sha256:...' # hashicorp/terraform:1.13.5
```

Values starting with `$` (CI variable interpolation) or already containing a digest are left untouched.

#### Built-in stem mappings

The stem is the key name with `_VERSION`, `_TAG`, or `_DIGEST` stripped (prefix or suffix):

| Stem(s) | Docker image |
|---|---|
| `TF`, `TERRAFORM` | `hashicorp/terraform` |
| `NODE`, `NODEJS` | `node` |
| `TRIVY` | `aquasec/trivy` |
| `JAVA` | `eclipse-temurin` |
| `ALPINE` | `alpine` |
| `PYTHON` | `python` |
| `GO`, `GOLANG` | `golang` |
| `RUBY` | `ruby` |
| `RUST` | `rust` |
| `DOTNET` | `mcr.microsoft.com/dotnet/sdk` |
| `KUBECTL` | `bitnami/kubectl` |
| `HELM` | `alpine/helm` |
| `POSTGRES` | `postgres` |
| `MYSQL` | `mysql` |
| `REDIS` | `redis` |
| `NGINX` | `nginx` |
| `SONAR`, `SONARQUBE` | `sonarsource/sonar-scanner-cli` |
| `AWS_CLI`, `AWSCLI` | `amazon/aws-cli` |
| `CURL` | `curlimages/curl` |
| `GIT_CLIFF` | `orhunp/git-cliff` |
| `DOCKER`, `DIND` | `docker` |
| `KANIKO` | `gcr.io/kaniko-project/executor` |
| `GRADLE` | `gradle` |
| `MAVEN`, `MVN` | `maven` |
| `PHP` | `php` |
| `ELASTICSEARCH`, `ES` | `elasticsearch` |
| `MONGO`, `MONGODB` | `mongo` |
| `RABBITMQ` | `rabbitmq` |
| `GRYPE` | `anchore/grype` |
| `SEMGREP` | `semgrep/semgrep` |
| `COSIGN` | `cgr.dev/chainguard/cosign` |
| `PACKER` | `hashicorp/packer` |
| `VAULT` | `hashicorp/vault` |
| `GOLANGCI`, `GOLANGCI_LINT` | `golangci/golangci-lint` |
| `OPENTOFU`, `TOFU` | `ghcr.io/opentofu/opentofu` |
| `VALKEY` | `valkey/valkey` |
| `GRAFANA` | `grafana/grafana` |
| `PROMETHEUS` | `prom/prometheus` |
| `ALERTMANAGER` | `prom/alertmanager` |
| `TRAEFIK` | `traefik` |
| `CADDY` | `caddy` |
| `TELEGRAF` | `telegraf` |
| `BASH` | `bash` |
| `SELENIUM` | `selenium/standalone-chrome` |
| `SYFT` | `anchore/syft` |

For images not in this list, add a `tag-mappings` entry to `.shapin.json`:

```json
{
  "tag-mappings": {
    "MYAPP": "registry.internal/myapp",
    "TF": "myregistry.internal/mirror/terraform"
  }
}
```

User-supplied mappings override the built-ins.

#### Dependency proxy

Images pulled through the [GitLab Dependency Proxy](https://docs.gitlab.com/ee/user/packages/dependency_proxy/) use a CI variable as their registry prefix:

```yaml
image: ${CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX}/node:24.13.0-alpine3.23
image: ${CI_DEPENDENCY_PROXY_DIRECT_GROUP_IMAGE_PREFIX}/alpine:3.20
```

Shapin automatically strips the proxy prefix and resolves the underlying Docker Hub image to a digest:

```yaml
image: node@sha256:cd6fb7... # node:24.13.0-alpine3.23
image: alpine@sha256:... # alpine:3.20
```

Both `${VAR}/` and `$VAR/` syntaxes are supported for `CI_DEPENDENCY_PROXY_GROUP_IMAGE_PREFIX` and `CI_DEPENDENCY_PROXY_DIRECT_GROUP_IMAGE_PREFIX`.

> **Note:** The GitLab Dependency Proxy only supports Docker Hub images. Shapin resolves the stripped image name against Docker Hub, which matches what the proxy itself does.

The `image: name:` map form is also supported:

```yaml
image:
  name: maildev/maildev:2.2.1
  entrypoint: [""]
# →
image:
  name: maildev/maildev@sha256:180ef5... # maildev/maildev:2.2.1
  entrypoint: [""]
```

#### Services

Docker images in `services:` blocks are pinned, both the bare form and the `name:` map form:

```yaml
services:
  - postgres:15
  - name: redis:7
    alias: cache
# →
services:
  - postgres@sha256:abc123... # postgres:15
  - name: redis@sha256:def456... # redis:7
    alias: cache
```

**`latest` warning:**
Using `latest` as a tag is not pinnable to a meaningful digest — a warning is printed on stderr and the image is left untouched:
```
warn: docker image postgres:latest: avoid 'latest' — pin to an explicit tag
```

**Limitations:**
- `extends:` and `!reference` template includes are not followed

---

### Forgejo Actions

Pins `uses: owner/repo@tag` refs to their commit SHA. Falls back to `code.forgejo.org` for community actions.

```yaml
- uses: actions/checkout@v1
# → - uses: actions/checkout@abc1234... # v1
```

**Branch ref warning:**
Same as GitHub Actions — a red warning is printed if the ref is a well-known branch name.

---

### CircleCI

Pins Docker `image:` tags inside `.circleci/config.yml` and `.circleci/config.yaml` to digests.

**Limitations:**
- CircleCI orbs use semver versioning with no SHA pinning API — only `image:` tags are pinned

---

### Bitbucket Pipelines

Pins Docker `image:` tags inside `bitbucket-pipelines.yml` and `bitbucket-pipelines.yaml` to digests.

**Limitations:**
- Bitbucket Pipes use semver versioning with no SHA pinning API — only `image:` tags are pinned

---

### Woodpecker CI

Pins Docker `image:` tags inside `.woodpecker.yml`, `.woodpecker.yaml`, and any `.yml`/`.yaml` inside `.woodpecker/`.

**Limitations:**
- Woodpecker plugin steps are pinned by Docker image digest, but there is no SHA pinning API for the plugin registry itself

---

### Dockerfile

Pins `FROM image:tag` lines to digests at any depth. The `AS alias` is preserved. The original tag is recorded on the line above as a comment — Docker does not allow inline comments on `FROM` lines.

```dockerfile
FROM golang:1.27.4-alpine AS builder
# →
# golang:1.27.4-alpine
FROM golang@sha256:... AS builder
```

`FROM scratch` is left untouched. Flags such as `--platform=$BUILDPLATFORM` are preserved, and the digest is the multi-arch index, valid on every platform.

**Images from build args:** when the image or its tag comes from an `ARG` with a default value, the default is pinned:

```dockerfile
ARG GO_VERSION=1.27.4
FROM golang:${GO_VERSION} AS builder
# →
ARG GO_VERSION=1.27.4@sha256:6c84d9...
FROM golang:${GO_VERSION} AS builder
```

The `FROM` line expands to `golang:1.27.4@sha256:…`, and `--build-arg GO_VERSION=…` still overrides the whole value. `ARG BASE=alpine:3.20` used as `FROM ${BASE}` is pinned the same way. This is only done when the arg is used nowhere else than as that `FROM` reference — appending a digest would break `${GO_VERSION}-alpine` or `RUN echo $GO_VERSION` — otherwise a warning is printed.

#### GitLab CI `spec: inputs:` defaults

When a GitLab CI file declares its inputs using the `spec: inputs:` preamble with a nested `default:` version, Shapin pins the default value and updates the `description:` field:

```yaml
# before
spec:
  inputs:
    TF_IMAGE_DIGEST:
      default: "1.14.8"
      description: "SHA256 digest of hashicorp/terraform"

# after
spec:
  inputs:
    TF_IMAGE_DIGEST:
      default: "sha256:42ecfb..."
      description: "SHA256 digest of hashicorp/terraform:1.14.8"
```

The `$[[ inputs.TF_IMAGE_DIGEST ]]` forwarding references in `include:` component inputs are left untouched.

---

### Docker Compose

Pins `image:` tags in `docker-compose.yml`, `docker-compose.yaml`, `docker-compose.*.yml`, `compose.yml`, and `compose.yaml` files at any depth.

---

### Terraform

Pins the `?ref=` of Git module sources in `*.tf` files to the commit SHA, keeping the original ref as a trailing comment:

```hcl
module "vpc" {
  source = "git::https://github.com/terraform-aws-modules/terraform-aws-vpc.git?ref=v5.0.0"
  # → source = "git::https://github.com/terraform-aws-modules/terraform-aws-vpc.git?ref=26c38a66f12e7c6c93b6a2ba127ad68981a48671" # v5.0.0
}
```

Supported source forms: `git::https://…`, `git::ssh://…`, the `github.com/…` and `bitbucket.org/…` shorthands, and `git@host:path`. A `//subdir` and other query parameters (e.g. `depth=1`) are preserved. Annotated tags are resolved to the commit they point to. Single-line blocks (`module "x" { source = "…" }`) are pinned too; the ref is then recorded as `/* v5.0.0 */`, since a `#` comment would swallow the closing brace.

Refs are resolved with the Git smart HTTP protocol (the same request as `git ls-remote`), so any Git host works — GitHub, GitLab, Forgejo/Codeberg, Bitbucket or a self-hosted server — without a forge API. SSH sources are looked up over HTTPS on the same host. For private repositories, `--github-token`, `--gitlab-token` and `--forgejo-token` are sent to github.com, `--gitlab-host` and `--forgejo-host` respectively, and never to any other host. Already-pinned sources are checked for drift like actions.

This is controlled by `--pin-refs`.

**Limitations:**
- Terraform Registry modules (`source = "org/name/provider"` + `version = "…"`) cannot be pinned to a SHA and are left untouched
- Providers are not handled — use `.terraform.lock.hcl` (`terraform providers lock`) to pin their checksums
- Sources without `?ref=` (default branch) and `*.tf.json` files are left untouched

---

## When do you need a token?

| Operation | Token needed? |
|---|---|
| Pinning Docker images | No for public images; `--registry-auth` for [private registries](#private-registries) |
| Pinning GitHub Actions `uses:` | Recommended — `--github-token` (anonymous limit: 60 requests/hour) |
| Pinning GitLab components (public) | No — uses the public GitLab API |
| Pinning GitLab components (private) | Yes — `--gitlab-token` |
| Pinning Forgejo actions | No for public, `--forgejo-token` for private (sent to `--forgejo-host` only) |
| Pinning Terraform Git modules | No for public repositories; the matching host token for private ones |
| Scanning already-pinned files | Same as pinning — already-pinned refs are re-resolved once per run for drift detection |

Prefer passing tokens through the `GITHUB_TOKEN` / `GITLAB_TOKEN` / `FORGEJO_TOKEN` environment variables (or CI secrets) rather than storing them in a committed `.shapin.json`.

### Private registries

Registry access is anonymous by default. With `--registry-auth`, Shapin reads the credentials saved by `docker login` from `$DOCKER_CONFIG/config.json` (default `~/.docker/config.json`): inline `auths` entries, per-registry `credHelpers` and the default `credsStore` (`docker-credential-*` helpers on `PATH`, such as `desktop`, `osxkeychain`, `pass` or `ecr-login`).

```sh
docker login registry.example.com
shapin --path . --registry-auth
```

Each credential is only sent:

- to the registry it was saved for — exact host and port, so credentials for `registry.example.com` are not used for `registry.example.com:5000` or `other.example.com`;
- or to that registry's token service when it is on the same host, plus two well-known pairs: Docker Hub (`auth.docker.io`) and GitLab.com (`registry.gitlab.com` → `gitlab.com`);
- over HTTPS only, and never on a redirected request.

When a registry's token service is on another host, the credentials are not sent and the error says so. Credentials never appear in the output, warnings or errors.

`--registry-auth` is accepted on the command line only, not in `.shapin.json`: a configuration file committed in a scanned repository (for example in a pull request) cannot make Shapin use your credentials.

In GitHub Actions, run `docker/login-action` before Shapin and pass `--registry-auth`.

## Rate limiting

API calls are automatically retried on HTTP 429 (rate limited) or 503 responses. The retry delay is read from the `Retry-After` or `X-RateLimit-Reset` headers, falling back to 60 seconds. Up to 3 retries are attempted before giving up.

## What it can't do

- **Some private registry setups** — with `--registry-auth`, identity tokens (OAuth refresh tokens saved by some `docker login` flows) are not used, and credentials are never sent to a token service on another host than the registry (except Docker Hub and GitLab.com) — for example a self-hosted GitLab registry whose token service is the GitLab instance
- **Plain-HTTP registries** — registries are always contacted over HTTPS; a registry with a port (`registry.local:5000/app:1.0`) is supported but must serve HTTPS
- **Build args combined with other text** — `FROM golang:${GO_VERSION}-alpine`, or a build arg also used outside `FROM`, cannot be pinned; a warning is printed
- **Branch refs** — pinning `@main` resolves to the current HEAD SHA, which will become stale — use tags when possible
- **Unknown GitLab CI variable prefixes** — component paths starting with `$SPLIT_GLOBAL_COMPONENT_ROOT` or similar custom variables cannot be resolved
- **`parallel: matrix:` image arrays** — matrix values are CI variables resolved at runtime; Shapin cannot pin array entries like `IMAGE: [alpine:3.20, debian:12]`

## Dependencies

Shapin has minimal runtime dependencies, all managed via Go modules.

**Selection** — dependencies are chosen to be small, well-maintained, and auditable. The full dependency list with pinned versions and checksums is declared in [`go.mod`](go.mod) and [`go.sum`](go.sum).

**Obtaining** — dependencies are fetched by the Go toolchain (`go mod download`) during development and CI builds. All checksums are verified against `go.sum` and the [Go checksum database](https://sum.golang.org) on every build.

**Tracking** — [Dependabot](https://github.com/Kirskov/Shapin/blob/main/.github/dependabot.yml) is configured to open weekly pull requests for outdated Go module and GitHub Actions dependencies. Security advisories are tracked via GitHub's dependency graph and the `Vulnerabilities` OpenSSF Scorecard check.

## Support

Only the **latest release** is actively supported. When a new version is published, the previous release is no longer maintained.

| Type | Included |
|---|---|
| Security vulnerability fixes | Yes — latest release only |
| Bug fixes | Yes — latest release only |
| Backports to older releases | No |

**A release stops receiving security updates as soon as a newer version is published.** Users should upgrade to the latest release to remain protected.

For bug reports open a [GitHub Issue](https://github.com/Kirskov/Shapin/issues). For security vulnerabilities follow the [private disclosure process](SECURITY.md). There is no formal LTS program — upgrading is straightforward as Shapin is a single self-contained binary.
