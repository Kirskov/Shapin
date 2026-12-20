# Private registries

Registry access is anonymous by default. With `--registry-auth`, Shapin reads the credentials saved by `docker login` from `$DOCKER_CONFIG/config.json` (default `~/.docker/config.json`): inline `auths` entries, per-registry `credHelpers` and the default `credsStore` (`docker-credential-*` helpers on `PATH`, such as `desktop`, `osxkeychain`, `pass` or `ecr-login`).

```sh
docker login registry.example.com
shapin --path . --registry-auth
```

Each credential is only sent:

- to the registry it was saved for — exact host and port, so credentials for `registry.example.com` are not used for `registry.example.com:5000` or `other.example.com`;
- or to that registry's token service when it is on the same host, plus two well-known pairs: Docker Hub (`auth.docker.io`) and GitLab.com (`registry.gitlab.com` → `gitlab.com`);
- over HTTPS only, and never on a redirected request.

When a registry's token service is on another host, the credentials are not sent and the error says so. Credentials never appear in the output, warnings or errors.

`--registry-auth` is accepted on the command line only: a configuration file committed in a scanned repository (for example in a pull request) cannot make Shapin use your credentials. A `.shapin.json` that sets `registry-auth` is an error.

In GitHub Actions, run `docker/login-action` before Shapin and pass `--registry-auth`.
