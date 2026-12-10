#!/usr/bin/env bash
# Pack test-output/ for sharing (peer IPs included: they are public nodes).
set -euo pipefail
cd "$(dirname "$0")/.."
f="powclock-test-$(date +%Y%m%d-%H%M).tar.gz"
tar czf "$f" test-output
echo "wrote $f"
