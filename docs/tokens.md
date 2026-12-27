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
| Pinning a series tag (`@v4`) | Same as pinning, plus one listing of the repository's tags to find the release it points to |
| Scanning already-pinned files | Same as pinning — already-pinned release tags are re-resolved once per run for drift detection; series tags (`# v4`, `# node:20`) are not |
| `--check --fail-on-alias` | Same as pinning, plus one listing of the tags of each Git alias, and one manifest download for each image tag that may be an alias. Docker Hub counts a manifest download as a pull (anonymous limit: 100 pulls per 6 hours per IP) |
| Updating pinned refs (`--update`) | Same tokens as pinning. Each pinned dependency's tags are listed, and with a cooldown GitHub commit dates are fetched too: set `--github-token`, or the anonymous limit is reached quickly |

Prefer passing tokens through the `GITHUB_TOKEN` / `GITLAB_TOKEN` / `FORGEJO_TOKEN` / `GITEA_TOKEN` environment variables (or CI secrets) rather than storing them in a committed `.shapin.json`.

The hosts tokens are sent to (`--gitlab-host`, `--forgejo-host`, `--gitea-actions-url`) are accepted on the command line only, not in `.shapin.json`: a config file committed in the scanned repository (for example in a merge request) cannot redirect a CI token to another server.

## Rate limiting

API calls are automatically retried on HTTP 429 (rate limited) or 503 responses. The retry delay is read from the `Retry-After` or `X-RateLimit-Reset` headers, falling back to 60 seconds. Up to 3 retries are attempted before giving up.
