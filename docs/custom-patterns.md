# Custom files and patterns

Two `.shapin.json` settings extend what Shapin scans.

**`custom-files`** reads files outside the standard locations with a built-in format. `as` is one of `github`, `gitlab`, `forgejo`, `gitea`, `circleci`, `bitbucket`, `woodpecker`, `dockerfile`, `compose`, `terraform`.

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
- **Drift:** an already pinned `name:tag@sha256:…` is checked against the registry; a rebuilt tag produces a notice, as for other images. Series tags (`node:20`, `alpine:3`) move on every release and are not checked; `--fail-on-alias` reports them.
- **Precedence:** `custom-files` and `custom-patterns` take precedence over the built-in formats, and a file is handled by a single provider. A custom pattern on `docker-compose.yml` therefore replaces the Compose provider for that file.
- **Options:** custom patterns follow `--pin-images`. `custom-files` follow the options of their format. `--registry-auth` applies to both.
- **pre-commit:** the hooks only run when a standard file is staged. For your custom files, override `files` in your `.pre-commit-config.yaml`.
