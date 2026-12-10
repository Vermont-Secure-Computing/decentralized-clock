#!/usr/bin/env bash
# Run the clock against live peers for N minutes (default 30), with
# per-message debug logging, then summarize.
# Usage: scripts/04_live_run.sh [minutes] [config]
set -uo pipefail
cd "$(dirname "$0")/.."
mins=${1:-30}
cfg=${2:-test-output/live.toml}
[ -f "$cfg" ] || { echo "no $cfg; run scripts/03_make_config.sh first"; exit 1; }
. scripts/_lib.sh; ensure_binary
rm -f test-output/arrivals.csv
echo "== running for $mins min; log: test-output/live_run.log (Ctrl-C stops early)"
echo "   dashboard: http://127.0.0.1:8077/"
POWCLOCK_DEBUG=1 ./powclock -config "$cfg" > test-output/live_run.log 2>&1 &
pid=$!
sleep 2
if grep -q "dashboard NOT started" test-output/live_run.log; then
  echo "!! dashboard did not start (port in use?). Another powclock, e.g. the demo, may be running:"
  pgrep -fl powclock | grep -v $pid || true
  echo "!! stop it (pkill -f 'powclock -config demo.toml') and re-run; continuing without dashboard."
fi
trap 'kill $pid 2>/dev/null' INT TERM
end=$(( $(date +%s) + mins*60 ))
while kill -0 $pid 2>/dev/null && [ "$(date +%s)" -lt "$end" ]; do
  sleep 30
  n=0; [ -s test-output/arrivals.csv ] && n=$(( $(wc -l < test-output/arrivals.csv) - 1 ))
  printf "\r  %s  blocks logged: %s   " "$(date +%H:%M:%S)" "$n"
done
echo
kill $pid 2>/dev/null; wait $pid 2>/dev/null
echo "== connection summary"
grep -E 'connected' test-output/live_run.log | sed -E 's/^[0-9/ :]+//' | sort | uniq -c | head -40
echo "== errors (first 20 distinct)"
grep -E 'retry in|headers:|block notify:' test-output/live_run.log | sed -E 's/^[0-9/ :]+//; s/\(retry in.*//' | sort | uniq -c | sort -rn | head -20
echo "== messages received by type"
grep -E '<- ' test-output/live_run.log | sed -E 's/.*\] [^ ]+: <- ([a-z0-9]+|command [0-9]+).*/\1/' | sort | uniq -c | sort -rn | head -20
echo "== last report"
awk '/ local$/{buf=""} {buf=buf $0 "\n"} END{printf "%s", buf}' test-output/live_run.log | grep -vE '<- |connected|retry' | tail -20
if command -v python3 >/dev/null; then python3 scripts/analyze_arrivals.py test-output/arrivals.csv | tee test-output/analysis.txt; fi
