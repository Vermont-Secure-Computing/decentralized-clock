#!/usr/bin/env bash
# Build the binary and run the offline test suite. Needs Go >= 1.24.
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p test-output
echo "== go version"; go version
echo "== unit tests"
go test ./... 2>&1 | tee test-output/unit_tests.txt
echo "== build"
go build -o powclock ./cmd/powclock
./powclock -presets | tee test-output/presets.txt
echo "OK: ./powclock built"
