# Contributing to Shapin

Thank you for your interest in contributing!

## Reporting issues

Open an issue on [GitHub](https://github.com/Kirskov/Shapin/issues) with:

- A clear description of the problem
- The command you ran and the full output
- The relevant CI file(s) if applicable

## Development setup

```sh
git clone https://github.com/Kirskov/Shapin.git
cd Shapin
go build -o shapin ./cmd/shapin
go test ./...
```

Requires Go 1.25+.

## Running tests

### Locally

```sh
# Run the full test suite
go test ./...

# Run with verbose output
go test -v ./...

# Run a specific package
go test ./internal/providers/...
go test ./internal/scanner/...

# Run fuzz tests (example, 30 seconds)
go test ./internal/providers/ -fuzz=FuzzDockerResolveImages -fuzztime=30s
```

No secrets or external services are required — all tests use fake HTTP servers via `net/http/httptest`.

To try a change against real forges and registries, run Shapin on the fake CI files in [`examples/`](examples/README.md), which cover every provider.

### What the tests cover

| Package | What is tested |
|---|---|
| `internal/providers` | Each provider's `IsMatch`, `Resolve`, image pinning, action pinning, drift detection, retry logic |
| `internal/scanner` | File discovery, exclusion patterns, dry-run mode, concurrent processing, diff output |

A passing run looks like:
```
ok  github.com/Kirskov/Shapin/internal/providers  0.45s
ok  github.com/Kirskov/Shapin/internal/scanner    0.12s
ok  github.com/Kirskov/Shapin/cmd/shapin          0.01s
```

### In CI

`.github/workflows/ci.yml` runs on every push to `main` and every pull request:

| Job | What it checks |
|---|---|
| Test | `go test -race` on Linux, with a coverage floor of 80% |
| Test (windows-2025), Test (macos-26) | `go test` on the other platforms releases ship binaries for |
| Lint | `gofmt -l`, `go vet`, and that `go mod tidy` changes nothing |
| Build release targets | The five targets of a release still compile |
| Docker image (build and run) | The `Dockerfile` builds, and the image passes the smoke test below |
| Pinning, CodeQL, gosec, Syft + Grype | Every ref of the repository is pinned; static analysis; known vulnerabilities |

The smoke test, `.github/scripts/smoke.sh`, runs Shapin the way a user would: `--version` prints the expected version, and `--check` passes on a pinned tree and exits `1` on an unpinned one. A release runs it on each binary, on its own platform, and on the Docker image before it is pushed: nothing is published that was not run.

Results are visible in the GitHub Actions tab. All checks must pass before a PR can be merged.

## Making changes

1. Fork the repository and create a branch from `main`
2. Make your changes
3. Run the tests: `go test ./...`
4. Open a pull request

## Acceptance requirements

All contributions must meet the following requirements before being merged:

**Code style**
- Follow standard Go conventions (`gofmt`, `go vet`)
- Keep functions focused and small — prefer clarity over cleverness
- Do not introduce new dependencies without prior discussion in an issue
- New providers must implement the `contract.Provider` interface

**Testing policy**

All major changes MUST add or update tests. A major change is any of the following:
- A new provider or resolver
- A new CLI flag or config option
- A change to existing regex patterns or parsing logic
- A bug fix (must include a regression test reproducing the bug)
- A change to the scanner's file discovery or processing logic

Requirements:
- New providers require tests in `internal/providers/providers_test.go` using a fake HTTP server (see existing providers for examples)
- Regex or parsing changes require table-driven tests covering the new and previous behaviour
- Bug fixes must include a test that fails before the fix and passes after
- Run the full test suite before submitting: `go test ./...`
- PRs that reduce test coverage without justification will not be merged

**Security**
- Do not introduce hardcoded credentials, tokens, or secrets
- New HTTP requests must go through `doWithRetry` and use HTTPS only
- Path inputs must be validated with `assertWithinRoot`

**Pull request**
- PRs must target the `main` branch
- Each PR should address a single concern — split unrelated changes
- The PR description must explain what changed and why
- All CI checks (see [In CI](#in-ci)) must pass before review

## Commit style

This project uses [Conventional Commits](https://www.conventionalcommits.org):

```
feat: add support for new provider
fix: skip commented image lines
docs: update README
chore: update dependencies
refactor: extract helper function
test: add cases for prefix stem matching
```

A change that breaks existing usage — a setup that passed before now fails, an option is removed or renamed, or a config key is now rejected — adds `!` after the type (or the scope), and a `BREAKING CHANGE:` footer that says what breaks and how to adapt:

```
fix!: reject registry-auth in the config file

BREAKING CHANGE: registry-auth in .shapin.json is now an error.
Pass --registry-auth on the command line.
```

The release notes list these commits under **Breaking Changes**. They only keep the subject line, so the `!` is what marks the change.

## Adding a provider

1. Create `internal/providers/myprovider.go` implementing the `contract.Provider` interface
2. Register it in `internal/scanner/runner.go`
3. Add tests in `internal/providers/providers_test.go`
4. Document it in `README.md` under `## Providers`

## Adding a built-in stem mapping

Built-in mappings live in `internal/providers/util.go` in the `builtinStemMappings` map. Add the stem (uppercase) and the corresponding Docker Hub image path. Update the table in `README.md`.

## Developer Certificate of Origin (DCO)

All commits must include a `Signed-off-by` trailer asserting that you are legally authorized to submit the contribution under the project's license. Add it with:

```sh
git commit -s -m "feat: my change"
```

This produces a trailer like:
```
Signed-off-by: Your Name <your@email.com>
```

The DCO check runs automatically on every pull request and will fail if any commit is missing the sign-off. See the [DCO](DCO) file for the full text.

## Code of Conduct

Please read our [Code of Conduct](CODE_OF_CONDUCT.md) before contributing.
