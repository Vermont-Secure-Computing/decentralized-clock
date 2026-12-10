#!/usr/bin/env bash
# Build the binary and run the offline test suite. Needs Go >= 1.24.
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p test-output
if command -v go >/dev/null 2>&1; then
  echo "== go version"; go version
  echo "== unit tests"
  go test ./... 2>&1 | tee test-output/unit_tests.txt
  echo "== build"
  go build -o powclock ./cmd/powclock
else
  echo "Go not installed: skipping unit tests, using a prebuilt binary"
  . scripts/_lib.sh; ensure_binary
fi
./powclock -presets | tee test-output/presets.txt
echo "OK: ./powclock ready"
