#!/usr/bin/env bash
# Runs a built Shapin the way a user would:
#   --version names the expected version;
#   --check passes on a pinned tree and exits 1 on an unpinned one.
#
# Usage: smoke.sh <expected version> <binary>
#        SHAPIN_IMAGE=<image> smoke.sh <expected version>   (Docker image)
set -euo pipefail

want=$1
bin=${2:-}

base=${RUNNER_TEMP:-${TMPDIR:-/tmp}}
if command -v cygpath >/dev/null; then
  base=$(cygpath -m "$base") # Windows: a path both bash and shapin.exe read
fi
dir="$base/shapin-smoke-$$"
mkdir -p "$dir/pinned/.github/workflows" "$dir/unpinned/.github/workflows"
trap 'rm -rf "$dir"' EXIT
printf 'jobs:\n  a:\n    runs-on: x\n    steps:\n      - uses: ./local\n' > "$dir/pinned/.github/workflows/ci.yml"
printf 'jobs:\n  a:\n    runs-on: x\n    steps:\n      - uses: actions/checkout@v4\n' > "$dir/unpinned/.github/workflows/ci.yml"

shapin() {
  if [ -n "${SHAPIN_IMAGE:-}" ]; then
    docker run --rm -v "$dir:$dir" "$SHAPIN_IMAGE" "$@"
  else
    "$bin" "$@"
  fi
}

version=$(shapin --version)
echo "$version"
case "$version" in
  "$want "*) ;;
  *) echo "::error::--version printed '$version', expected $want"; exit 1 ;;
esac

if ! shapin --path "$dir/pinned" --check; then
  echo "::error::--check failed on a pinned tree"
  exit 1
fi

code=0
shapin --path "$dir/unpinned" --check || code=$?
if [ "$code" -ne 1 ]; then
  echo "::error::--check on an unpinned tree exited $code, expected 1"
  exit 1
fi
echo "smoke test passed"
