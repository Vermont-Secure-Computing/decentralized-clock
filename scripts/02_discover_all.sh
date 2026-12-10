#!/usr/bin/env bash
# Resolve DNS seeds and probe candidate peers for every preset.
# Output per chain: test-output/discover_<chain>.txt
# Usage: scripts/02_discover_all.sh [chain ...]     (default: all presets)
set -uo pipefail
cd "$(dirname "$0")/.."
mkdir -p test-output
[ -x ./powclock ] || go build -o powclock ./cmd/powclock
chains=("$@")
if [ ${#chains[@]} -eq 0 ]; then
  chains=(bitcoin bitcoin-cash litecoin dogecoin zcash digibyte monero)
fi
for c in "${chains[@]}"; do
  echo "== discover $c"
  ./powclock discover -probe 40 -n 6 "$c" > "test-output/discover_$c.txt" 2>&1
  status=$?
  reach=$(grep -cE '^# [0-9a-f.:\[\]]+ +[0-9.]+(ms|s) ' "test-output/discover_$c.txt" || true)
  grep -E '^# seed ' "test-output/discover_$c.txt" | sed 's/^/   /'
  echo "   exit=$status  responding peers=$reach"
  grep -E '^peers = ' "test-output/discover_$c.txt" | sed 's/^/   /'
done
echo
echo "Details in test-output/discover_*.txt"
