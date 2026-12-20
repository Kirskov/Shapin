# Tokens and rate limits

## When do you need a token?

| Operation | Token needed? |
|---|---|
| Pinning Docker images | No for public images; `--registry-auth` for [private registries](private-registries.md#private-registries) |
| Pinning GitHub Actions `uses:` | Recommended — `--github-token` (anonymous limit: 60 requests/hour) |
| Pinning GitLab components (public) | No — uses the public GitLab API |
| Pinning GitLab components (private) | Yes — `--gitlab-token` |
| Pinning Forgejo actions | No for public, `--forgejo-token` for private (sent to `--forgejo-host` only) |
| Pinning Gitea actions | By default resolved on github.com: same as GitHub Actions. With `--gitea-actions-url`, `--gitea-token` for private actions (sent to that host only) |
| Pinning Terraform Git modules | No for public repositories; the matching host token for private ones |
| Scanning already-pinned files | Same as pinning — already-pinned refs are re-resolved once per run for drift detection |
| Updating pinned refs (`--update`) | Same tokens as pinning. Each pinned dependency's tags are listed, and with a cooldown GitHub commit dates are fetched too: set `--github-token`, or the anonymous limit is reached quickly |

Prefer passing tokens through the `GITHUB_TOKEN` / `GITLAB_TOKEN` / `FORGEJO_TOKEN` / `GITEA_TOKEN` environment variables (or CI secrets) rather than storing them in a committed `.shapin.json`.

A token from the environment is never sent to a host chosen by the config file: if `.shapin.json` sets `gitlab-host`, `forgejo-host` or `gitea-actions-url` to a non-default host while the matching `GITLAB_TOKEN`, `FORGEJO_TOKEN` or `GITEA_TOKEN` is set, Shapin stops with an error. A config file can be committed in the scanned repository (for example in a merge request), and must not be able to redirect a CI token to another server. To confirm the host, pass it on the command line (`--gitlab-host https://gitlab.mycompany.com`), or pass the token on the command line.

## Rate limiting

API calls are automatically retried on HTTP 429 (rate limited) or 503 responses. The retry delay is read from the `Retry-After` or `X-RateLimit-Reset` headers, falling back to 60 seconds. Up to 3 retries are attempted before giving up.
