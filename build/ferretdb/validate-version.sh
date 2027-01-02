#!/usr/bin/env bash
# Release artifacts from this SQLite fork must never use FerretDB v2 tags.
set -euo pipefail
if [[ ! "${1:-}" =~ ^v1\.[0-9]+\.[0-9]+$ ]]; then
  echo "Expected a FerretDB v1 release tag (v1.MINOR.PATCH), got: ${1:-}" >&2
  # Explain a manually supplied git describe value from between releases.
  if [[ "${1:-}" =~ ^(v1\.[0-9]+\.[0-9]+)-([0-9]+)-g[0-9a-f]+$ ]]; then
    echo "The branch is ${BASH_REMATCH[2]} commit(s) past ${BASH_REMATCH[1]}, so there is no tag to infer." >&2
    echo "Release the new commits as the next version (./build.sh release-ferretdb)," >&2
    echo "or use menu 13 to calculate the next minor from CHANGELOG.md." >&2
  fi
  exit 1
fi
