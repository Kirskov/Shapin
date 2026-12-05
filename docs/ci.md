# CI integration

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
      ghcr.io/kirskov/shapin@sha256:b34b85f9d3c2855f479df520f74cd9c51c5a0ac3ba01c2cc3573c96da2677632 \
      --path /repo --check
```

With `--update` and `--fail-on-update`, the check also fails when a pinned ref has a newer release, which is useful in a scheduled job (see [Updating pinned refs](updates.md#ci-check-mode)).

`--check` works with every output format: combine it with `--format sarif` to get annotations and a failing job in one run (upload the SARIF file in a step with `if: always()`).

## GitHub Action

The repository is also a GitHub Action. It builds Shapin from the action's own source, so pinning the action to a commit SHA pins the exact code that runs (no binary is downloaded). It uses `actions/setup-go`, which puts Go on the `PATH` for the following steps of the job.

```yaml
- uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1

- uses: Kirskov/Shapin@215f0ea876b34174357e36f607e37ccbfdf4ea0a # v1.10.0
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
| `gitea-token` | | Sent only to `--gitea-actions-url` (set it through `args`) |

Annotations and a failing job in one run:

```yaml
- uses: Kirskov/Shapin@215f0ea876b34174357e36f607e37ccbfdf4ea0a # v1.10.0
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
    rev: 215f0ea876b34174357e36f607e37ccbfdf4ea0a # v1.10.0
    hooks:
      - id: shapin        # fail the commit if a ref is not pinned (--check)
      # - id: shapin-pin  # or pin in place; review and stage the changes, then commit again
```

The hooks run only when a file Shapin handles is staged, and scan the whole repository. They need network access to resolve refs; set `GITHUB_TOKEN` in your shell to avoid the anonymous GitHub rate limit. `pre-commit autoupdate --freeze` pins `rev` to a commit SHA.
