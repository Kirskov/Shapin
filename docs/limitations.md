# What it can't do

- **Some private registry setups** — with `--registry-auth`, identity tokens (OAuth refresh tokens saved by some `docker login` flows) are not used, and credentials are never sent to a token service on another host than the registry (except Docker Hub and GitLab.com) — for example a self-hosted GitLab registry whose token service is the GitLab instance
- **Plain-HTTP registries** — registries are always contacted over HTTPS; a registry with a port (`registry.local:5000/app:1.0`) is supported but must serve HTTPS
- **Build args combined with other text** — `FROM golang:${GO_VERSION}-alpine`, or a build arg also used outside `FROM`, cannot be pinned; a warning is printed
- **Branch refs** — pinning `@main` resolves to the current HEAD SHA, which will become stale — use tags when possible
- **Unknown GitLab CI variable prefixes** — component paths starting with `$SPLIT_GLOBAL_COMPONENT_ROOT` or similar custom variables cannot be resolved
- **Some updates** — `--update` does not move `_DIGEST` version variables, Dockerfile `ARG` values or images matched by custom patterns, and the cooldown is not available for Terraform modules and Docker images (no release dates). See [Updating pinned refs](updates.md)
- **`parallel: matrix:` image arrays** — matrix values are CI variables resolved at runtime; Shapin cannot pin array entries like `IMAGE: [alpine:3.20, debian:12]`
