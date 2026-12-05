# Updating pinned refs

Shapin can move refs that are already pinned to newer release tags. **Updates are off by default**: without `--update` (or `"update"` in `.shapin.json`), Shapin never changes a ref that is already pinned.

```bash
# Show the updates allowed within the same major version (dry run, writes nothing)
shapin --path . --update minor

# Apply them
shapin --path . --update minor --dry-run=false
```

```diff
- - uses: actions/checkout@b4ffde65f46336ab88eb53be808477a3936bae11 # v4.1.1
+ - uses: actions/checkout@11bd71901bbe5b1630ceea73d27597364c9af683 # v4.2.2
```

Shapin rewrites the SHA and the version comment together. As with pinning, the default dry run only prints the diff.

## What is updated

| Ref | Example | Dependency name (for `update-ignore`) |
|---|---|---|
| GitHub and Forgejo actions | `uses: actions/checkout@<sha> # v4.1.1` | `actions/checkout` (owner/repo, without a sub-path) |
| GitLab CI components | `component: gitlab.com/org/project/build@<sha> # 1.2.0` | the component path as written, before the `@` |
| Terraform Git module sources | `source = "git::https://github.com/org/module.git?ref=<sha>" # v5.0.0` | `github.com/org/module` (host and path, without `https://` or `.git`) |

Only refs pinned with a version comment are updated: Shapin needs the comment to know the current version. A ref pinned during the same run gets that comment too, so it is updated in the same pass. For example, with `--update minor`, `actions/checkout@v4.1.0` is pinned directly to the newest `v4.x.y`.

Docker images, `_DIGEST` version variables and refs that follow a branch are not updated (see [Upgrading pinned refs](usage.md#upgrading-pinned-refs) to upgrade them by hand).

## Update levels

`--update` sets the largest version bump allowed:

| Level | `v4.1.2` can move to | `v4.1` can move to | `v4` can move to |
|---|---|---|---|
| `none` (default) | — | — | — |
| `patch` | `v4.1.3` | — | — |
| `minor` | `v4.1.3`, `v4.2.0` | `v4.2` | — |
| `major` | `v4.1.3`, `v4.2.0`, `v5.0.0` | `v4.2`, `v5.0` | `v5` |

- **Disable major updates:** use `minor`.
- **Disable minor updates:** use `patch`.
- **Disable updates:** use `none`, or leave the option out.

The newest tag allowed is chosen. Shapin also follows these rules:

- **The tag keeps its precision.** A ref on `v4` follows major tags only, so it moves to `v5` and never to `v4.2.0`. That is why `v4` cannot move with `patch` or `minor`.
- **The tag keeps its prefix.** `v1.2.0` moves only to tags that start with `v`, and `1.2.0` only to tags without one.
- **Pre-releases and suffixed tags are skipped.** For example, `v5.0.0-rc.1` and `v2.1.0-beta`. A current tag that is not a plain version (`main`, `v1.2.3-rc1`) is never updated.
- **The new commit SHA is checked** before it is written, like any SHA returned by a remote.

## Cooldown

`--update-cooldown-days N` only allows tags whose commit is at least `N` days old. A release published by mistake, or by a compromised maintainer account, is often pulled within a few days. With a cooldown, Shapin waits until a release has been around for that long before it moves to it. When the newest allowed tag is too recent, Shapin picks the newest older tag that is old enough.

```bash
shapin --path . --update minor --update-cooldown-days 7
```

The commit date is read from the GitHub, Forgejo and GitLab APIs. Terraform module sources are read over the Git protocol, which carries no dates. With a cooldown set, those modules are therefore not updated, and Shapin prints a warning for each one.

## Excluding dependencies

`--update-ignore` takes a comma-separated list of dependency names. Each entry can be an exact name or a glob pattern (`*` does not match `/`). Dependencies on the list are still pinned, but never updated.

```bash
shapin --path . --update major --update-ignore 'actions/checkout,my-org/*'
```

The name of each kind of dependency is listed in [What is updated](#what-is-updated).

## Config file

```json
{
  "update": "minor",
  "update-cooldown-days": 7,
  "update-ignore": [
    "actions/checkout",
    "my-org/*",
    "github.com/terraform-aws-modules/terraform-aws-vpc"
  ]
}
```

As with other options, flags on the command line take precedence over the config file.

## CI check mode and tokens

`--check` never applies updates, so a CI gate does not fail just because a newer release exists. The update options are still validated: an invalid level is an error.

Updates list the tags of every pinned dependency. When a cooldown is set, Shapin also reads commit dates. On GitHub, this quickly exceeds the anonymous limit of 60 requests per hour, so set `GITHUB_TOKEN` (see [Tokens and rate limits](tokens.md)). Tags are listed once per dependency per run, and tokens are sent only to their own host, as during pinning.
