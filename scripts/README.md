# Test scripts

**Prerequisite:** Go 1.21+ to build from source. See "Installing Go" in the main [README](../README.md#installing-go) (macOS: `brew install go`; Windows: `winget install GoLang.Go`; Linux: the official tarball from go.dev/dl). Without Go, the scripts fall back to a prebuilt binary.

Run from anywhere. If Go isn't installed, the scripts fetch a prebuilt binary from the `binaries` branch (Linux, macOS, Windows; amd64/arm64). Everything is written to `test-output/` (gitignored).

```
scripts/01_build_and_unit_test.sh   # offline: go test + build
scripts/02_discover_all.sh          # DNS seeds + handshake probes, every preset (~1-2 min)
scripts/03_make_config.sh           # test-output/live.toml from discovered peers
scripts/04_live_run.sh 30           # run the clock 30 min with debug logging, then summarize
scripts/05_bundle_results.sh        # tar up test-output/ to share
```

Single chain or a specific node:

```
scripts/02_discover_all.sh monero
./powclock discover -noseeds -candidates 1.2.3.4,5.6.7.8 dogecoin
POWCLOCK_DEBUG=1 ./powclock -config test-output/live.toml
```

While 04 runs, open **http://127.0.0.1:8077/** for the dashboard. `./powclock -config demo.toml` shows it with synthetic chains, no network needed.

What to look for:

- **02**: do the seeds resolve, and do peers answer the handshake? A chain with zero responders points to a wrong constant (magic, port, protocol version) or dead seeds.
- **04, "messages received"**: Bitcoin-family chains should show `inv` and/or `headers`. Monero should show command `2008` (fluffy block) or `2001`. If you see `inv` but never `headers`, the empty-locator `getheaders` trick isn't working on that chain.
- **04, analysis**: mean interval roughly near target (30 min is short, so expect large scatter for 10-minute chains) and timestamp-minus-arrival within tens of seconds.
