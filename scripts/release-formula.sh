#!/bin/sh
# Render the tap formula into dist/ramroom.rb using this release's archive hashes.
set -eu
cd "$(dirname "$0")/.."
exec python3 scripts/package-release.py formula "${1:-$(cat plugin/bin/VERSION)}"
