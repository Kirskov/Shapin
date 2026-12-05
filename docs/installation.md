# Installation

## One-liner (Linux / macOS)

```sh
curl -fsSL https://raw.githubusercontent.com/Kirskov/Shapin/e8a95171f967cd9ece1a8e10135c42e90daa6fba/install.sh | sh
```

The script URL is pinned to a commit SHA so the install script itself cannot be tampered with. Supports Ubuntu, Debian, Kali, Arch, Alpine, Red Hat, Fedora, and macOS. The script will automatically detect your OS and architecture, download the correct binary, and install it to `/usr/local/bin`.

If you hit GitHub API rate limits (common on shared corporate networks), pass a [personal access token](https://github.com/settings/tokens) with the `public_repo` scope:

```sh
curl -fsSL https://raw.githubusercontent.com/Kirskov/Shapin/e8a95171f967cd9ece1a8e10135c42e90daa6fba/install.sh | GITHUB_TOKEN=ghp_xxx sh
```

To install a specific version, use the [Manual](#manual) method below.

## Manual

All releases are [immutable](https://docs.github.com/en/repositories/releasing-projects-on-github/managing-releases-in-a-repository#immutable-releases) — the Git tag, commit SHA, and release assets are locked and cannot be modified or deleted after publication.

Download the binary for your platform from the [releases page](https://github.com/Kirskov/Shapin/releases), verify the signature, and move it to your PATH:

```sh
# Example for Linux amd64
curl -fsSL https://github.com/Kirskov/Shapin/releases/download/v1.11.0/shapin-v1.11.0-linux-amd64 -o shapin
curl -fsSL https://github.com/Kirskov/Shapin/releases/download/v1.11.0/shapin-v1.11.0-linux-amd64.sigstore.json -o shapin.sigstore.json
cosign verify-blob shapin \
  --bundle shapin.sigstore.json \
  --certificate-identity "https://github.com/Kirskov/Shapin/.github/workflows/release.yml@refs/tags/v1.11.0" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com"
chmod +x shapin
sudo mv shapin /usr/local/bin/
```

## Docker

Images are published to GHCR and available for `linux/amd64` and `linux/arm64`. Always reference by digest, not tag:

```sh
docker run --rm -v $(pwd):/repo ghcr.io/kirskov/shapin@sha256:361319842cc75515e39addd3e8ff35587e10378714ae42204375bdb09cf0d7f6 # v1.11.0 --path /repo
```

Apply changes (disable dry-run):

```sh
docker run --rm -v $(pwd):/repo ghcr.io/kirskov/shapin@sha256:361319842cc75515e39addd3e8ff35587e10378714ae42204375bdb09cf0d7f6 # v1.11.0 --path /repo --dry-run=false
```

With API tokens:

```sh
docker run --rm \
  -v $(pwd):/repo \
  -e GITHUB_TOKEN=ghp_xxx \
  -e GITLAB_TOKEN=glpat_xxx \
  ghcr.io/kirskov/shapin@sha256:361319842cc75515e39addd3e8ff35587e10378714ae42204375bdb09cf0d7f6 # v1.11.0 --path /repo
```

The digest for each release is listed on the [releases page](https://github.com/Kirskov/Shapin/releases). Update the digest when upgrading to a new version.

### Verify the image signature

Images are signed with [cosign](https://github.com/sigstore/cosign) keyless signing via GitHub Actions OIDC. Verify before running:

```sh
cosign verify \
  --certificate-identity "https://github.com/Kirskov/Shapin/.github/workflows/release.yml@refs/tags/v1.11.0" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
  ghcr.io/kirskov/shapin@sha256:361319842cc75515e39addd3e8ff35587e10378714ae42204375bdb09cf0d7f6 # v1.11.0
```

## Verify release integrity

Every release asset can be verified using three independent mechanisms:

**1. Checksum verification** — a `checksums.txt` SHA-256 manifest is included in every release:

```sh
# Download the binary and checksum file
curl -fsSL https://github.com/Kirskov/Shapin/releases/download/v1.11.0/shapin-v1.11.0-linux-amd64 -o shapin-v1.11.0-linux-amd64
curl -fsSL https://github.com/Kirskov/Shapin/releases/download/v1.11.0/checksums.txt -o checksums.txt

# Verify (expected output: "shapin-v1.11.0-linux-amd64: OK")
sha256sum --ignore-missing -c checksums.txt
```

**2. cosign bundle signature** — each binary is signed with [cosign](https://github.com/sigstore/cosign) keyless signing via the Sigstore transparency log:

```sh
curl -fsSL https://github.com/Kirskov/Shapin/releases/download/v1.11.0/shapin-v1.11.0-linux-amd64 -o shapin
curl -fsSL https://github.com/Kirskov/Shapin/releases/download/v1.11.0/shapin-v1.11.0-linux-amd64.sigstore.json -o shapin.sigstore.json
cosign verify-blob shapin \
  --bundle shapin.sigstore.json \
  --certificate-identity "https://github.com/Kirskov/Shapin/.github/workflows/release.yml@refs/tags/v1.11.0" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com"
# Expected output: Verified OK
```

**3. SLSA provenance attestation** — build provenance is attested via the SLSA L3 generator and included in every release as `multiple.intoto.jsonl`:

```sh
curl -fsSL https://github.com/Kirskov/Shapin/releases/download/v1.11.0/multiple.intoto.jsonl -o multiple.intoto.jsonl
slsa-verifier verify-artifact shapin \
  --provenance-path multiple.intoto.jsonl \
  --source-uri github.com/Kirskov/Shapin \
  --source-tag v1.11.0
# Expected output: PASSED: SLSA verification passed
```

## Build from source

```sh
git clone https://github.com/Kirskov/Shapin.git
cd Shapin
go build -o shapin ./cmd/shapin
```
