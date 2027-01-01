#!/usr/bin/env bash
# Builds Macondo's engine (macondo-zig), which puzzle generation runs, into
# the given folder: from the Macondo module go.mod requires, whose zigcore/
# comes with it, so the engine is always the one that version expects. It
# needs the Zig that version's zigcore/build.zig.zon names, and jq.
#
#   deploy/build-macondo-engine.sh <folder>
set -euo pipefail

cd "$(dirname "$0")/.."
out=${1:?usage: build-macondo-engine.sh <folder>}
mkdir -p "$out"
out=$(cd "$out" && pwd)

src=$(go mod download -json github.com/domino14/macondo | jq -r .Dir)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# The module cache is read-only: the build's cache and output go elsewhere.
# x86_64_v3 (AVX2), as the bot Lambda's build: every Fargate x86 host has it.
(cd "$src/zigcore" && zig build -Doptimize=ReleaseFast -Dtarget=x86_64-linux \
  -Dcpu=x86_64_v3 -p "$work/out" --cache-dir "$work/cache")
cp "$work/out/bin/macondo-zig" "$out/"
