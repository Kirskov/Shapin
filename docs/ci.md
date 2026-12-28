# CI integration

## CI check mode

`--check` turns Shapin into a CI gate: it never modifies files and exits with code `1` when the repository is not fully pinned, so a pull request that adds `uses: actions/checkout@v4` or `image: node:22` fails.

| Exit code | Meaning |
|---|---|
| `0` | Every ref is pinned and no warning was reported |
| `1` | At least one ref would be pinned, a warning was reported (Git release tag that moved, `latest` tag, ref that cannot be resolved, alias with `--fail-on-alias`), a file could not be processed, `--path` is not a directory, or Shapin itself failed |

Notices are not warnings and do not fail the check: an image tag rebuilt on a new digest is reported on stderr as a notice, because the pinned digest still works.

A warning fails the check on purpose: a ref that cannot be resolved (network error, missing tag) cannot be verified as pinned.

```yaml
- uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1

- name: Check that every ref is pinned
  env:
    GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}
  run: |
    docker run --rm -v "$PWD:/repo" -e GITHUB_TOKEN \
      ghcr.io/kirskov/shapin@sha256:00062a250244a658bab248443caf773f2cd37282ef6afb6e3f7f25e5cf8b8b75 \
      --path /repo --check
```

With `--update` and `--fail-on-update`, the check also fails when a pinned ref has a newer release, which is useful in a scheduled job (see [Updating pinned refs](updates.md#ci-check-mode)).

### Require release tags

A pin records the tag it was made from (`@<sha> # v4`). When that tag is a series that moves to every new release, the comment does not say which release is pinned, and `--update` can only move to the next series (`v5`). Add `--fail-on-alias` to make the check fail on such tags and get the release to write instead:

```bash
shapin --path . --check --fail-on-alias
```

```text
.github/workflows/ci.yml: actions/cache@v3 is an alias that moves to new releases: use v3.5.0
compose.yml: docker image python:slim is an alias that moves to new releases: use python:3.15.3-slim-trixie
compose.yml: docker image node:alpine is an alias that moves to new releases: use a release tag
```

| Reported as an alias | Examples | Not an alias |
|---|---|---|
| Git tags with fewer than three version numbers | `v4`, `v4.2`, `1` | `v4.2.2`, `v4.2.2-rc1` |
| Branches and channels | `main`, `stable`, `nightly`, `lts` | |
| Image tags with no number or one | `alpine`, `slim`, `lts-alpine`, `node:20`, `node:20-alpine` | `latest`, which has its own warning; `sha-1a2b3c` |
| Image tags with two numbers, when the image's manifest records a more precise version | `golang:1.23` (manifest: `1.23.12-bookworm`), `alpine:3.20` | `postgres:16.1` (manifest: `16.1`) |

The suggested release is the `vX.Y.Z` tag on the pinned commit for Git refs, and the `org.opencontainers.image.version` annotation of the manifest for images. Without one (`node:alpine` only records `26-alpine`), the warning asks for a release tag. An image without that annotation is not flagged when its tag has two numbers.

`--fail-on-alias` requires `--check`. It can also be set in `.shapin.json` as `"fail-on-alias": true`, but then every run must use `--check`. With the GitHub Action, pass it through `args`:

```yaml
- uses: Kirskov/Shapin@dac0f19cdaefeaf16e5765ee472a34ad62964d3f # v1.13.1
  with:
    args: --fail-on-alias
```

`--check` works with every output format: combine it with `--format sarif` to get annotations and a failing job in one run (upload the SARIF file in a step with `if: always()`).

## GitHub Action

The repository is also a GitHub Action. It builds Shapin from the action's own source, so pinning the action to a commit SHA pins the exact code that runs (no binary is downloaded). It uses `actions/setup-go`, which puts Go on the `PATH` for the following steps of the job.

```yaml
- uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1

- uses: Kirskov/Shapin@dac0f19cdaefeaf16e5765ee472a34ad62964d3f # v1.13.1
```

| Input | Default | Description |
|---|---|---|
| `mode` | `check` | `check`: never write, fail if a ref is unpinned, a release tag moved, or a ref cannot be verified. `dry-run`: print the changes without failing. `write`: pin the files in place. |
| `path` | `.` | Path to scan, relative to the workspace |
| `format` | `text` | `text`, `json` or `sarif` |
| `output` | | Write the report to this file instead of the log |
| `args` | | Extra flags, separated by spaces (e.g. `--pin-images=false`) |
| `github-token` | `${{ github.token }}` | Sent only to github.com |
| `gitlab-token` | | Sent only to `--gitlab-host` |
| `forgejo-token` | | Sent only to `--forgejo-host` |
| `gitea-token` | | Sent only to `--gitea-actions-url` (set it through `args`) |

Annotations and a failing job in one run:

```yaml
- uses: Kirskov/Shapin@dac0f19cdaefeaf16e5765ee472a34ad62964d3f # v1.13.1
  with:
    format: sarif
    output: shapin.sarif

- uses: github/codeql-action/upload-sarif@915412ff23e8b7659517e607487dbeae018f2934 # v4.39.5
  if: always()
  with:
    sarif_file: shapin.sarif
```

## pre-commit

Two [pre-commit](https://pre-commit.com) hooks are available. pre-commit builds Shapin from the pinned `rev` with Go (downloaded automatically if it is not installed).

```yaml
repos:
  - repo: https://github.com/Kirskov/Shapin
    rev: dac0f19cdaefeaf16e5765ee472a34ad62964d3f # v1.13.1
    hooks:
      - id: shapin        # fail the commit if a ref is not pinned (--check)
      # - id: shapin-pin  # or pin in place; review and stage the changes, then commit again
```

The hooks run only when a file Shapin handles is staged, and scan the whole repository. They need network access to resolve refs; set `GITHUB_TOKEN` in your shell to avoid the anonymous GitHub rate limit. `pre-commit autoupdate --freeze` pins `rev` to a commit SHA.
