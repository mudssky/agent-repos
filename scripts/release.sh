#!/usr/bin/env bash
set -euo pipefail

tag=${1:?expected a stable vMAJOR.MINOR.PATCH tag}
if ! [[ "$tag" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  echo 'Expected a stable vMAJOR.MINOR.PATCH tag' >&2
  exit 1
fi

# A fresh directory prevents stale binaries from being attached to a release.
mkdir dist
export CGO_ENABLED=0
for os in linux darwin windows; do
  for arch in amd64 arm64; do
    asset="agent-repos_${os}_${arch}"
    if [[ "$os" == windows ]]; then asset+=.exe; fi
    GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags="-s -w -X main.version=$tag" -o "dist/$asset" .
  done
done
cd dist
sha256sum agent-repos_* > SHA256SUMS
