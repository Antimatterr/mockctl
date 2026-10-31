#!/bin/sh
# Writes the Homebrew formula for a release built by `make release TAG=…`
# into a tap checkout. Usage: scripts/formula.sh <github-owner> <tag> <tap-dir>
set -eu
owner=$1 tag=$2 tap=$3
dist="$(dirname "$0")/../dist"
sha=$(shasum -a 256 "$dist/mockctl-$tag-darwin-universal.tar.gz" | cut -d' ' -f1)
mkdir -p "$tap/Formula"
sed -e "s|{{OWNER}}|$owner|g" -e "s|{{TAG}}|$tag|g" -e "s|{{VERSION}}|${tag#v}|g" -e "s|{{SHA256}}|$sha|g" \
  "$(dirname "$0")/../packaging/homebrew/mockctl.rb.tmpl" > "$tap/Formula/mockctl.rb"
echo "wrote $tap/Formula/mockctl.rb for $tag"
