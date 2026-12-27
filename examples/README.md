# Examples

Fake CI files covering every provider. Use them to see what Shapin does, or to test a change against real registries and forges. Nothing here runs: GitHub, Forgejo and the other CI systems only read these paths at the root of a repository.

Each file mixes these kinds of entries:

- **unpinned refs and images**, which Shapin pins;
- **refs and images already pinned to old versions**, which are checked for drift and moved by `--update`;
- **cases left as is**, which are local actions, branch refs, `latest`, `FROM scratch`, `slsa-github-generator`, Terraform registry modules, orbs and pipes;
- **aliases**, tags that move to new releases (`actions/cache … # v3`, `redis:7.2-alpine`, `golang:1.23`, `python:slim`, `node:alpine`), which pass `--check` and fail `--check --fail-on-alias`, with the release to use when Shapin can find it;
- **refs that cannot be resolved**, which are reported (so `--check` fails), and **commented-out refs**, which are ignored.

| File | Provider |
|---|---|
| `.github/workflows/ci.yml` | GitHub Actions: actions (quoted and flow style), sub-directory action, reusable workflow, `docker://` action, container (both forms) and service images |
| `.github/actions/setup/action.yml` | GitHub composite action |
| `.github/actions/docker-build/action.yml` | GitHub Docker action: `image: Dockerfile` is a path, left as is |
| `.forgejo/workflows/ci.yml` | Forgejo Actions (fallback to code.forgejo.org) |
| `.gitea/workflows/ci.yml`, `.gitea/actions/setup/action.yml` | Gitea Actions (resolved on github.com, or on `--gitea-actions-url`) |
| `.gitlab-ci.yml` | GitLab CI: components (one quoted), `$CI_SERVER_FQDN`, version inputs, `image: name:` (block and flow mapping), services, Dependency Proxy, `name:` keys that are not images, an anchored `image: *alias` |
| `.gitlab/ci/plan.yml` | GitLab `spec: inputs:` default |
| `.circleci/config.yml` | CircleCI |
| `bitbucket-pipelines.yml` | Bitbucket Pipelines |
| `.woodpecker.yml`, `.woodpecker/deploy.yml` | Woodpecker CI |
| `images/app.df`, `images/debug.df` | Dockerfile: `ARG` tag, `--platform`, `AS` alias, variants, lowercase `from`, `FROM` with no tag, stage names. They are read as Dockerfiles through `custom-files`; the `.df` name keeps OpenSSF Scorecard from flagging their deliberately unpinned images |
| `compose.yml` | Docker Compose: ghcr.io and `docker.io/…` images, an image with no tag, an image built locally, aliases (`golang:1.23`, `python:slim`, `node:alpine`) next to a two-number release (`postgres:16.1`) |
| `terraform/main.tf` | Terraform Git module sources: `git::https`, `github.com` shorthand, `//subdir`, single-line block, https port |
| `ci/pipeline.yml`, `Makefile` | `custom-files` and `custom-patterns` from `examples/.shapin.json` |

Do not add files named `Dockerfile*` or `*.dockerfile` here: Scorecard scans Dockerfiles anywhere in the repository and would report their unpinned images.

## Running

Run from this directory, so that `examples/.shapin.json` (custom files and patterns) is loaded. Set `GITHUB_TOKEN`: the anonymous GitHub API limit of 60 requests per hour is quickly reached.

```bash
cd examples

# What would be pinned (dry run, writes nothing)
go run ../cmd/shapin

# Images only, or CI refs and Terraform modules only: the summary says what was not checked
go run ../cmd/shapin --pin-refs=false
go run ../cmd/shapin --pin-images=false

# Updates too, by level
go run ../cmd/shapin --update patch
go run ../cmd/shapin --update minor
go run ../cmd/shapin --update major --update-ignore 'actions/*,postgres'

# CI gate: exits 1 (unpinned refs, 'latest', branch ref)
go run ../cmd/shapin --check

# CI gate that also fails on aliases (v3, redis:7.2-alpine, python:slim)
go run ../cmd/shapin --check --fail-on-alias

# CI gate that also fails on available updates
go run ../cmd/shapin --check --update minor --fail-on-update

# Self-hosted forges: the hosts are command line only
go run ../cmd/shapin --gitlab-host https://gitlab.example.com --forgejo-host https://git.example.com
```

`--gitlab-host`, `--forgejo-host`, `--gitea-actions-url` and `--registry-auth` cannot be set in `.shapin.json`: they decide where tokens and credentials are sent, and a config file can come from the scanned repository. A config file that sets one is an error.

Avoid `--dry-run=false` here, or restore the files afterwards with `git checkout -- .`.

These files are excluded from the repository's own `shapin --check` by the `exclude` patterns of the root `.shapin.json`. `TestExamplesExcludedFromSelfCheck` fails if a file is added deeper than those patterns reach.
