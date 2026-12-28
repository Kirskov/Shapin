# Usage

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

## Listing what is already pinned

A run that changes nothing reports how many refs are already pinned. Add `--verbose` (or `"verbose": true` in `.shapin.json`) to list them, with their line and original tag:

```text
$ shapin --path . --verbose

Already pinned:
  .github/workflows/ci.yml
      18  uses: actions/checkout@3d3c42e5aac5… # v7.0.1
      20  uses: actions/setup-go@d8cbb8045d7f… # v7.1.0
  Dockerfile
       2  FROM golang@sha256:f70850ef6ce3…  # golang:1.27.4-alpine
Everything already pinned — 3 ref(s) in 2 file(s).
```

Hashes are shortened for display. `--verbose` only affects the text format: JSON and SARIF output are unchanged.

## Upgrading pinned refs

Shapin can update pinned actions, components, Terraform modules and Docker images for you, within a version level you choose: see [Updating pinned refs](updates.md). Updates are off by default.

To upgrade a pinned ref by hand, update it and rerun `shapin`.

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
| `--path` | `.` | Path to the project to scan. A path that is not a directory is an error, so a mistyped path cannot pass `--check` |
| `--dry-run` | `true` | Show diff without writing files |
| `--check` | `false` | CI mode: never write files, exit `1` if any ref is unpinned, a release tag moved, or a ref cannot be verified (see [CI check mode](ci.md#ci-check-mode)) |
| `--pin-refs` | `true` | Pin `uses:`, `component:` and Terraform module `?ref=` refs to SHAs |
| `--pin-images` | `true` | Pin Docker `image:` tags to digests |
| `--update` | `none` | Update pinned refs and images to newer tags: `none`, `patch`, `minor` or `major` (see [Updating pinned refs](updates.md)) |
| `--update-cooldown-days` | `0` | Only update to tags whose commit is at least this many days old |
| `--update-ignore` | — | Comma-separated dependency names or glob patterns never updated |
| `--fail-on-update` | `false` | With `--check` and `--update`: also fail when an allowed update exists (see [CI check mode](updates.md#ci-check-mode)) |
| `--fail-on-alias` | `false` | With `--check`: also fail on tags that move to new releases (`v4`, `node:alpine`) and suggest a release (see [Require release tags](ci.md#require-release-tags)) |
| `--verbose` | `false` | Text output: also list the refs that are already pinned, per file and line |
| `--registry-auth` | `false` | Use the Docker CLI credentials for private registries (see [Private registries](private-registries.md#private-registries)); command line only |
| `--exclude` | — | Comma-separated glob patterns of files to skip |
| `--config` | `.shapin.json`, `.config/shapin.json` or `.config/.shapin.json` | Path to config file |
| `--github-token` | `$GITHUB_TOKEN` | GitHub API token |
| `--gitlab-token` | `$GITLAB_TOKEN` | GitLab API token |
| `--gitlab-host` | `https://gitlab.com` | GitLab instance URL; command line only |
| `--forgejo-host` | `https://codeberg.org` | Forgejo instance URL; command line only |
| `--forgejo-token` | `$FORGEJO_TOKEN` | Forgejo API token |
| `--gitea-actions-url` | `https://github.com` | Where Gitea downloads short action refs: its `DEFAULT_ACTIONS_URL`, or the instance URL when set to `self` (see [Gitea Actions](providers.md#gitea-actions)); command line only |
| `--gitea-token` | `$GITEA_TOKEN` | Gitea API token, sent only to `--gitea-actions-url` |
| `--output` | — | Write output to a file instead of stdout |
| `--format` | `text` | Output format: `text`, `json`, or `sarif` |

Tokens can also be set via environment variables `GITHUB_TOKEN` and `GITLAB_TOKEN`.

Warnings (a Git release tag that moved, branch refs, resolution failures) and notices (an image tag rebuilt on a new digest) are always written to stderr, so they never pollute `--output` or piped output. Warnings fail `--check`; notices do not.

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

All flags can be set in a config file, except the command-line-only ones listed below. CLI flags always take precedence over the config file. Shapin looks for it in the current directory, in one of these places:

- `.shapin.json`;
- `.config/shapin.json`;
- `.config/.shapin.json`.

The `.config/` directory follows the [dot-config](https://dot-config.github.io) convention and keeps the project root uncluttered. Only one of these files may exist: if Shapin finds several, it stops with an error naming them. Remove the extra ones, or choose one with `--config`.

The default config file is optional, but a file passed explicitly with `--config` must exist — a missing file is an error.

```json
{
  "dry-run": false,
  "pin-refs": true,
  "pin-images": false,
  "update": "minor",
  "github-token": "ghp_...",
  "exclude": [
    ".github/workflows/generated.yml",
    ".gitlab/auto-*.yml"
  ]
}
```

`--gitlab-host`, `--forgejo-host`, `--gitea-actions-url` and `--registry-auth` are accepted on the command line only. A config file can be committed in the scanned repository (for example in a merge request): it must not choose where tokens and credentials are sent. A config file that sets one of them is an error, so that the option is not silently ignored.
