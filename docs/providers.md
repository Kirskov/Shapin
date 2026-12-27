# Providers

## Supported files

The tool scans recursively under `--path`, skipping `node_modules`, `.git`, `vendor`, `dist`, and `.terraform`.

- **GitHub Actions**:
  - Any `.yml`/`.yaml` file inside `.github/workflows/` (and subdirectories)
  - Action metadata files `action.yml` / `action.yaml` at any depth — composite actions (`runs.steps[].uses`) at the root, in `.github/actions/`, or in the subdirectories of an action repository. Files under `.forgejo/` and `.gitea/` are skipped, since their `uses:` refer to Forgejo or Gitea actions
- **GitLab CI**:
  - `.gitlab-ci.yml` / `.gitlab-ci.yaml` / `.gitlab-ci-*.yml` at any depth (supports monorepos where each subdirectory is its own project)
  - Any `.yml`/`.yaml` file inside `.gitlab/` and its subdirectories, at any depth
- **CircleCI**: `.circleci/config.yml` / `.circleci/config.yaml`
- **Bitbucket Pipelines**: `bitbucket-pipelines.yml` / `bitbucket-pipelines.yaml`
- **Forgejo Actions**: any `.yml`/`.yaml` file inside `.forgejo/workflows/` (and subdirectories)
- **Gitea Actions**: any `.yml`/`.yaml` file inside `.gitea/workflows/` (and subdirectories), and `action.yml` / `action.yaml` files under a `.gitea/` directory
- **Woodpecker CI**:
  - `.woodpecker.yml` / `.woodpecker.yaml` at the root
  - Any `.yml`/`.yaml` file inside `.woodpecker/` and its subdirectories
- **Dockerfiles**: `Dockerfile`, `Dockerfile.*`, `*.dockerfile`, `*.Dockerfile` (at any depth) — pins `FROM image:tag` lines
- **Docker Compose**: `docker-compose.yml`, `docker-compose.yaml`, `docker-compose.*.yml`, `compose.yml`, `compose.yaml`
- **Terraform**: any `*.tf` file (at any depth) — pins Git module `source` refs

## GitHub Actions

Pins `uses: owner/repo@tag` refs to their commit SHA. Works anonymously, but `--github-token` is strongly recommended: anonymous GitHub API access is limited to 60 requests/hour per IP.

```yaml
- uses: actions/checkout@v4
# → - uses: actions/checkout@abc1234... # v4.2.2
```

**Version comment.** A series tag such as `v4` or `v4.2` moves to each new release of the series. The comment therefore records the release it points to (`v4.2.2`), found in the repository's tags. If no `vX.Y.Z` tag of the series points to the same commit, or the tags cannot be listed, the comment keeps the ref as written. The same applies to Forgejo and Gitea actions, GitLab components and Terraform modules.

**Drift.** Already-pinned refs (`@sha # tag`) are checked for drift: a warning is printed if a release tag such as `v4.2.2` now points to a different commit. A series tag (`# v4`, `# v4.2`) is not checked, because moving is what it is for; [`--fail-on-alias`](ci.md#require-release-tags) reports it instead.

**Pinned images.** A pinned image whose tag now points to another digest was rebuilt, usually on new base layers. The pinned digest still works, so Shapin prints a notice, not a warning, and `--check` passes. Image tags with no number or a single one (`alpine`, `node:20`) are not looked up. This applies to `image:` keys, GitLab `name:` keys and `services:` items, Dockerfiles and custom patterns. `--update` moves YAML images and Dockerfile `FROM` lines to the new digest (see [What is updated](updates.md#what-is-updated)).

**Other forms.** Quoted refs (`uses: "actions/checkout@v4"`) are pinned and keep their quotes. Images are pinned in the short form of a job container (`container: node:20`) and in Docker Hub actions (`uses: docker://alpine:3.20` → `uses: docker://alpine@sha256:… # alpine:3.20`), like `image:` keys; with no tag they are reported, as they follow `latest`.

**Flow style.** A YAML comment runs to the end of the line, so when the line goes on after the ref, the version comment is written at the end of it: `- { uses: actions/checkout@v4.2.2, with: { fetch-depth: 0 } }` becomes `- { uses: actions/checkout@abc1234..., with: { fetch-depth: 0 } } # v4.2.2`. The same applies to components, `image:` and `name:` keys in every YAML provider.

`slsa-framework/slsa-github-generator` is intentionally left on its tag: it must be referenced as `@vX.Y.Z` and fails when pinned to a SHA (OpenSSF Scorecard exempts it for the same reason).

**Branch ref warning:**
If a ref points to a well-known branch name (`main`, `master`, `develop`, `development`) or a common branch prefix (`feat/`, `fix/`, `bug/`, `hotfix/`, `feature/`, `bugfix/`, `release/`), a red warning is printed — the pinned SHA will become stale as the branch moves forward. Use a tag instead.

---

## GitLab CI

Scans `.gitlab-ci.yml`, `.gitlab-ci.yaml`, `.gitlab-ci-*.yml`, and any `.yml`/`.yaml` inside `.gitlab/` — at any directory depth, supporting monorepos where each subdirectory is its own project.

### Component refs

Component refs (`component: path@tag`, quoted or not) are pinned to their commit SHA using the GitLab tags API — no token required for public components.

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

For **private components**, pass `--gitlab-token`. Without it the component stays unpinned and is reported as a warning, which makes `--check` fail:
```
GitLab component .../private-comp@v1.0.0: ref v1.0.0: HTTP 404 — not pinned (try --gitlab-token if this is a private component)
```

Commented-out `component:` lines (and `uses:` lines in Actions workflows) are ignored.

**Branch ref warning:**
Same as GitHub Actions — if the component ref is a well-known branch name, a red warning is printed.

### Version inputs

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

### Built-in stem mappings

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

### Dependency proxy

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

### Services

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

An image with no tag at all (`image: postgres`) follows `latest` too and gets a `no tag` warning, except next to a `build:` key (the image is built locally) for an `image:` action input under `with:`, and for the `image:` of a Docker action under `runs:` (a Dockerfile path).

A `name:` key is only read as an image inside an `image:` mapping or a `services:` entry, including through a YAML anchor (`.img: &img` with `name: alpine:3.20`, used as `image: *img`, `<<: *img` or `- *img` under `services:`): `artifacts: name:` and `environment: name:` are left alone.

Images written with a Docker Hub host (`docker.io/library/alpine:3.20`, `docker.io/alpine:3.20`) are resolved on Docker Hub and keep their written name.

**Limitations:**
- `extends:` and `!reference` template includes are not followed

---

## Forgejo Actions

Pins `uses: owner/repo@tag` refs to their commit SHA. Falls back to `code.forgejo.org` for community actions.

```yaml
- uses: actions/checkout@v1
# → - uses: actions/checkout@abc1234... # v1.2.0
```

**Branch ref warning:**
Same as GitHub Actions — a red warning is printed if the ref is a well-known branch name.

---

## Gitea Actions

Pins `uses: owner/repo@tag` refs in `.gitea/workflows/` and in composite actions under `.gitea/`, and their `image:` tags.

A ref must be resolved where the runner will download the action. Gitea downloads short refs such as `actions/checkout@v4` from its `DEFAULT_ACTIONS_URL` setting, which is `github` by default. Shapin therefore resolves them on github.com by default, with `--github-token`:

```yaml
- uses: actions/checkout@v4
# → - uses: actions/checkout@abc1234... # v4.2.2
```

If your instance sets `DEFAULT_ACTIONS_URL = self` (actions mirrored on the instance), pass its URL with `--gitea-actions-url`. Shapin then uses that instance's API, and `--gitea-token` (or `$GITEA_TOKEN`) is sent to that host only:

```bash
shapin --path . --gitea-actions-url https://gitea.example.com
```

There is no fallback to another source in that case: an action missing on the instance is reported, not resolved elsewhere. A Forgejo instance that reads workflows from `.gitea/workflows/` downloads actions from its own `DEFAULT_ACTIONS_URL` (`https://data.forgejo.org` by default): set `--gitea-actions-url https://code.forgejo.org` for it.

Refs written as a full URL (`uses: https://gitea.com/actions/checkout@v4`) are left untouched.

---

## CircleCI

Pins Docker `image:` tags inside `.circleci/config.yml` and `.circleci/config.yaml` to digests.

**Limitations:**
- CircleCI orbs use semver versioning with no SHA pinning API — only `image:` tags are pinned

---

## Bitbucket Pipelines

Pins Docker `image:` tags inside `bitbucket-pipelines.yml` and `bitbucket-pipelines.yaml` to digests.

**Limitations:**
- Bitbucket Pipes use semver versioning with no SHA pinning API — only `image:` tags are pinned

---

## Woodpecker CI

Pins Docker `image:` tags inside `.woodpecker.yml`, `.woodpecker.yaml`, and any `.yml`/`.yaml` inside `.woodpecker/`.

**Limitations:**
- Woodpecker plugin steps are pinned by Docker image digest, but there is no SHA pinning API for the plugin registry itself

---

## Dockerfile

Pins `FROM image:tag` lines to digests at any depth. The `AS alias` is preserved. The original tag is recorded on the line above as a comment — Docker does not allow inline comments on `FROM` lines.

```dockerfile
FROM golang:1.27.4-alpine AS builder
# →
# golang:1.27.4-alpine
FROM golang@sha256:... AS builder
```

Instructions are case-insensitive (`from node:22` is pinned too). `FROM scratch` and earlier stage names (`FROM build AS final`) are left untouched; an image with no tag (`FROM node`) gets a `no tag` warning. Flags such as `--platform=$BUILDPLATFORM` are preserved, and the digest is the multi-arch index, valid on every platform.

**Images from build args:** when the image or its tag comes from an `ARG` with a default value, the default is pinned:

```dockerfile
ARG GO_VERSION=1.27.4
FROM golang:${GO_VERSION} AS builder
# →
ARG GO_VERSION=1.27.4@sha256:6c84d9...
FROM golang:${GO_VERSION} AS builder
```

The `FROM` line expands to `golang:1.27.4@sha256:…`, and `--build-arg GO_VERSION=…` still overrides the whole value. `ARG BASE=alpine:3.20` used as `FROM ${BASE}` is pinned the same way. This is only done when the arg is used nowhere else than as that `FROM` reference — appending a digest would break `${GO_VERSION}-alpine` or `RUN echo $GO_VERSION` — otherwise a warning is printed.

### GitLab CI `spec: inputs:` defaults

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

## Docker Compose

Pins `image:` tags in `docker-compose.yml`, `docker-compose.yaml`, `docker-compose.*.yml`, `compose.yml`, and `compose.yaml` files at any depth.

---

## Terraform

Pins the `?ref=` of Git module sources in `*.tf` files to the commit SHA, keeping the original ref as a trailing comment:

```hcl
module "vpc" {
  source = "git::https://github.com/terraform-aws-modules/terraform-aws-vpc.git?ref=v5.0.0"
  # → source = "git::https://github.com/terraform-aws-modules/terraform-aws-vpc.git?ref=26c38a66f12e7c6c93b6a2ba127ad68981a48671" # v5.0.0
}
```

Supported source forms: `git::https://…`, `git::ssh://…`, the `github.com/…` and `bitbucket.org/…` shorthands, and `git@host:path`. A `//subdir` and other query parameters (e.g. `depth=1`) are preserved. Annotated tags are resolved to the commit they point to. Single-line blocks (`module "x" { source = "…" }`) are pinned too; the ref is then recorded as `/* v5.0.0 */`, since a `#` comment would swallow the closing brace.

Refs are resolved with the Git smart HTTP protocol (the same request as `git ls-remote`), so any Git host works — GitHub, GitLab, Forgejo/Codeberg, Bitbucket or a self-hosted server — without a forge API. SSH sources are looked up over HTTPS on the same host, without the SSH port; the port of an `https://` source is kept. For private repositories, `--github-token`, `--gitlab-token` and `--forgejo-token` are sent to github.com, `--gitlab-host` and `--forgejo-host` respectively, and never to any other host. Already-pinned sources are checked for drift like actions, and a series ref (`?ref=v1`) gets the release it points to in its comment (`# v1.3.0`).

This is controlled by `--pin-refs`.

**Limitations:**
- Terraform Registry modules (`source = "org/name/provider"` + `version = "…"`) cannot be pinned to a SHA and are left untouched
- Providers are not handled — use `.terraform.lock.hcl` (`terraform providers lock`) to pin their checksums
- Sources without `?ref=` (default branch) and `*.tf.json` files are left untouched

---
