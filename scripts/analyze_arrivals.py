#!/usr/bin/env python3
"""Summarize a powclock arrivals.csv: per-stream block counts, mean interval
vs. target, and how far header timestamps sit from local arrival time.
Standard library only. Usage: analyze_arrivals.py arrivals.csv"""
import csv, statistics, sys
from collections import defaultdict

TARGET = {"bitcoin": 600, "bitcoin-cash": 600, "litecoin": 150, "dogecoin": 60,
          "zcash": 75, "monero": 120, "digibyte": 15}

rows = defaultdict(list)
peers = defaultdict(lambda: defaultdict(int))
path = sys.argv[1] if len(sys.argv) > 1 else "test-output/arrivals.csv"
try:
    f = open(path)
except FileNotFoundError:
    print(f"no {path}"); sys.exit(0)
with f:
    for r in csv.DictReader(f):
        rows[r["stream"]].append((float(r["local_arrival"]), float(r["header_timestamp"])))
        peers[r["stream"]][r["first_peer"]] += 1

if not rows:
    print("no blocks logged"); sys.exit(0)
print(f"{'stream':22s} {'blocks':>6s} {'mean int':>9s} {'target':>7s} {'ts-arr median':>14s} {'ts-arr IQR':>11s}  first-seen peers")
for s in sorted(rows):
    v = sorted(rows[s])
    n = len(v)
    tgt = TARGET.get(s.split("/")[0])
    if "/" in s and s.startswith("digibyte"):
        tgt = 75
    mean = (v[-1][0] - v[0][0]) / (n - 1) if n > 1 else float("nan")
    d = [ts - arr for arr, ts in v]   # header timestamp minus local arrival [s]
    med = statistics.median(d)
    iqr = (statistics.quantiles(d, n=4)[2] - statistics.quantiles(d, n=4)[0]) if n >= 4 else float("nan")
    fp = ", ".join(f"{p.split(':')[0]}:{c}" for p, c in sorted(peers[s].items(), key=lambda x: -x[1])[:4])
    print(f"{s:22s} {n:6d} {mean:9.1f} {str(tgt or '?'):>7s} {med:+14.1f} {iqr:11.1f}  {fp}")
print("\nts-arr = header timestamp minus local arrival. Should sit within tens of seconds;"
      "\nnegative means blocks reach you after their stamped time (normal: propagation + miner clocks).")
