# Architecture

This document describes the design of Shapin — the actions, actors, and data flow involved in scanning and pinning CI/CD files.

## Overview

Shapin is a CLI tool that walks a directory tree, identifies CI/CD configuration files, and rewrites floating tags (e.g. `@v4`, `:latest`) to immutable SHAs by querying upstream registries and APIs.

```
User
 └─▶ CLI (cmd/shapin)
       └─▶ Scanner
             ├─▶ Provider (GitHub Actions)  ─▶ GitHub API
             ├─▶ Provider (GitLab CI)       ─▶ GitLab API + Registry API
             ├─▶ Provider (Forgejo)         ─▶ Forgejo API
             ├─▶ Provider (Gitea)           ─▶ GitHub API, or Gitea API (--gitea-actions-url)
             ├─▶ Provider (CircleCI)        ─▶ Registry API
             ├─▶ Provider (Bitbucket)       ─▶ Registry API
             ├─▶ Provider (Woodpecker)      ─▶ Registry API
             ├─▶ Provider (Dockerfile)      ─▶ Registry API
             ├─▶ Provider (Docker Compose)  ─▶ Registry API
             └─▶ Provider (Terraform)       ─▶ Git smart HTTP (info/refs)
```

## Actors

| Actor | Description |
|---|---|
| **User** | Invokes the CLI with flags and a target path |
| **CLI** (`cmd/shapin`) | Parses flags, loads config, constructs the provider list, and delegates to the Scanner |
| **Scanner** (`internal/scanner`) | Walks the file tree, matches files to providers, dispatches resolution concurrently, writes results |
| **Provider** (`internal/providers`) | Implements file matching and content rewriting for a specific CI/CD system |
| **Docker Resolver** | Shared component used by all providers to resolve `image:tag` → `image@sha256:digest` via the Docker Registry HTTP API v2 |
| **GitHub API** | External: resolves `owner/repo@tag` → commit SHA for GitHub Actions `uses:` refs |
| **GitLab API** | External: resolves GitLab CI component refs and bare version variables; handles multi-document files (spec: preamble + pipeline body) |
| **Forgejo API** | External: resolves Forgejo Actions `uses:` refs |
| **Docker Registry** | External: resolves image tags to content-addressable digests (Docker Hub, GHCR, Quay.io, etc.) |

## Data flow

1. **CLI** reads flags and the optional config file (`.shapin.json`, `.config/shapin.json` or `.config/.shapin.json`), then calls `scanner.Run(cfg)`.
2. **Scanner** walks the directory tree, skipping `node_modules`, `.git`, `vendor`, `dist`.
3. For each file, the Scanner asks each **Provider** in order whether it matches (`IsMatch`). The first match wins.
4. Matched files are dispatched to a worker pool (8 concurrent workers).
5. Each worker reads the file and calls `provider.Resolve(content, pinActions, pinImages)`.
6. The **Provider** applies regex-based rewriting:
   - Action refs (`uses: owner/repo@tag`) → resolved via the upstream VCS API to a commit SHA.
   - Image refs (`image: name:tag`, `FROM name:tag`) → resolved via the Docker Registry API to a content digest.
   - GitLab `spec: inputs:` defaults → the nested `default:` version is pinned and the `description:` field updated.
   - Already-pinned refs are checked for drift: a Git release tag that moved is a warning, an image tag rebuilt on a new digest is a notice. Series tags are skipped, and reported with `--fail-on-alias`.
   - With an update policy (`--update`, off by default), pinned refs and images are moved to the newest tag allowed by the level, cooldown and ignore list (`update.go`, `update_sources.go`, `update_images.go`). `--check` skips this step unless `--fail-on-update` is set.
   - Some providers insert lines (e.g. the Dockerfile provider inserts a `# image:tag` comment above `FROM`).
7. If content changed, the Scanner computes an LCS-based diff and writes the updated file (or prints the diff in dry-run mode).
8. Results are reported in text, JSON, or SARIF format.

## Provider interface

Every provider implements `contract.Provider`:

```go
type Provider interface {
    Name() string
    IsMatch(relPath string) bool
    Resolve(content string, pinActions, pinImages bool) (string, error)
}
```

Adding a new provider requires only implementing this interface and registering it in `internal/scanner/runner.go`. No existing code needs modification.

## Concurrency model

The Scanner runs up to 8 file-processing goroutines concurrently. Each Provider uses a `syncCache` (a mutex-protected map) to deduplicate API calls — if two files reference the same action or image tag, only one HTTP request is made.

## External API interactions

| Provider | API | Auth |
|---|---|---|
| GitHub Actions | `api.github.com` | Optional `--github-token` (Bearer) |
| GitLab CI | Configurable host (default `gitlab.com`) | Optional `--gitlab-token` (`PRIVATE-TOKEN` header) |
| Forgejo | Configurable host, falls back to `code.forgejo.org` | Optional `--forgejo-token` (Bearer), sent to the configured host only |
| Gitea | `api.github.com` by default (Gitea's `DEFAULT_ACTIONS_URL`); with `--gitea-actions-url`, that instance's API, no fallback | `--github-token` by default; otherwise optional `--gitea-token` (Bearer), sent to that host only |
| All image providers | Docker Registry HTTP API v2 | Anonymous by default; with `--registry-auth`, Docker CLI credentials sent only to their own registry (or its same-host / well-known token service), over HTTPS, never on redirects — see `registry_auth.go` |
| Terraform | Git smart HTTP `info/refs` on the module's host | Optional basic auth with the GitHub / GitLab / Forgejo token, only for that token's own host |

For `--update`, tags are listed with the same hosts and credentials: the GitHub, Forgejo/Gitea and GitLab tag APIs (plus GitHub's commits API for commit dates when a cooldown is set), the registry `tags/list` endpoint (pagination is only followed on the same registry), and Git `info/refs` for Terraform. Listings are cached once per dependency per run.

All HTTP calls go through `doWithRetry`, which honours `Retry-After` and `X-RateLimit-Reset` headers and retries up to 3 times on HTTP 429 or 503.

## External software interfaces

### CLI

Shapin's primary interface is the command-line. All options are documented in [Flags](docs/usage.md#flags).

**Inputs:**
- `--path` — directory to scan (default: `.`)
- `--pin-refs` / `--pin-images` — controls which ref types are pinned
- `--dry-run` — when `true`, no files are written
- `--format` — output format: `text` (default), `json`, or `sarif`
- `--output` — redirect output to a file instead of stdout
- `--exclude` — glob patterns of files to skip
- Token flags / environment variables for authenticating to upstream APIs

**Outputs:**
- **stdout** (or `--output` file): human-readable diff (text), structured change list (JSON), or SARIF 2.1.0 report
- **stderr**: warnings (drift, branch refs, resolution failures, aliases with `--fail-on-alias`) and notices (rebuilt images) — never mixed into structured output
- **exit code `0`**: success (files may or may not have changed)
- **exit code non-zero**: fatal error (unreadable file, API failure on a pinned ref)

### Config file (`.shapin.json`)

All CLI flags can be persisted in a `.shapin.json` file in the current directory, or in `.config/shapin.json` / `.config/.shapin.json` (more than one is an error). CLI flags always take precedence. Full schema documented in [Config file](docs/usage.md#config-file).

```json
{
  "dry-run": false,
  "check": false,
  "pin-refs": true,
  "pin-images": true,
  "exclude": ["path/to/skip.yml"],
  "github-token": "...",
  "gitlab-token": "...",
  "forgejo-token": "...",
  "gitea-token": "...",
  "update": "minor",
  "update-cooldown-days": 7,
  "update-ignore": ["my-org/*"],
  "tag-mappings": { "MY_TOOL": "myorg/mytool" }
}
```

### JSON output schema

When `--format json` is used, stdout is a JSON array:

```json
[
  {
    "path": ".github/workflows/ci.yml",
    "changes": [
      {
        "line": 12,
        "old": "uses: actions/checkout@v4",
        "new": "uses: actions/checkout@abc1234...  # v4"
      }
    ]
  }
]
```

### SARIF output schema

When `--format sarif` is used, stdout is a [SARIF 2.1.0](https://docs.oasis-open.org/sarif/sarif/v2.1.0/sarif-v2.1.0.html) document suitable for upload to GitHub Code Scanning. Each result identifies the file path and line number of an unpinned ref.
