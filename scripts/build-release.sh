#!/bin/sh
# Run from a release checkout with Go and Python 3 on PATH.
set -eu
cd "$(dirname "$0")/.."
version=${1:-$(cat plugin/bin/VERSION)}
python3 scripts/package-release.py check-version "$version"
mkdir -p dist
stage=$(mktemp -d dist/.release.XXXXXX)
trap 'rm -rf "$stage"' EXIT
for os in linux darwin windows; do
  for arch in amd64 arm64; do
    name=ramroom-$os-$arch
    if [ "$os" = windows ]; then name=$name.exe; fi
    echo "Building $name ($version)"
    GOOS=$os GOARCH=$arch CGO_ENABLED=0 go build -trimpath -buildvcs=false \
      -ldflags="-s -w -X main.version=$version" -o "$stage/$name" ./cmd/ramroom
  done
done
python3 scripts/package-release.py package "$version" "$stage"
