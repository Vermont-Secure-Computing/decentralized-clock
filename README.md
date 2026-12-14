# decentralized-clock

**Sovereign Time:** run your own decentralized, permissionless time server.
Site: **https://sovereigntime.org** · Technical note: [The Physics of a Proof-of-Work Clock](https://sovereigntime.org/physics.html) ([PDF](https://sovereigntime.org/sovereign-time-physics.pdf), [Zenodo](https://zenodo.org/records/24848325)) · License: [MIT](LICENSE) · Cite: [CITATION.cff](CITATION.cff)

A clock that keeps time using nothing but proof-of-work networks.

The program runs a **headers-only light client** on several PoW chains, connecting only to peers **the user lists**. It records when each block header first arrives and uses that, plus what the headers say, to discipline the local oscillator. It uses no NTP, no GPS and no time server: time comes out of the combined work of the world's miners.

It's a physics demonstration first. Some will also read it as a statement.

## Idea

Each chain is a noisy, adversarially secured oscillator. Blocks arrive as a Poisson process with rate

$$\lambda_c(t) = \frac{1}{T_c}\, e^{\,h_g(t) - d_c(t)}$$

Here $T_c$ is the chain's target interval, $h_g$ is the log-hashrate of its mining group and $d_c$ is its log-difficulty. The difficulty controller keeps $h_g - d_c$ near zero over the long run, so the target interval is the frequency standard.

The client has two observables, and keeps them separate on purpose:

| mode | uses | trusts | precision |
|---|---|---|---|
| **rate** | arrival times + target intervals | only the difficulty controller | shot noise $\sim 1/\sqrt{N}$: about $10^{-3}$ per day, dominated by Kaspa |
| **timestamp** | header timestamps against arrival times | a PoW-weighted consensus of miners' clocks | about $10^{-6}$ in frequency, sub-second in time |

Rate mode is "time from first principles", and it's poor: worse than a cheap quartz crystal. Timestamp mode is excellent, but what it measures is time as miners report it, and anyone forging it has to pay for hashpower.

## How PoW time is defined and estimated

PoW time is **defined** as the weighted consensus of the chains' timestamps, the same way International Atomic Time is defined as the weighted average of an ensemble of clocks rather than measured against a truer one. No NTP, GPS or other reference enters anywhere.

A Kalman filter tracks the local oscillator's offset $\theta$, its frequency error $b$, and a bias $\beta_c$ for every stream. Each block measures

$$z = \text{ts} - x_{\text{arrival}} = \theta + \beta_c + \varepsilon, \qquad \varepsilon \sim \mathcal{N}(0, \sigma_c^2)$$

PoW time is then $x + \theta + \sum_c w_c\beta_c / \sum_c w_c$ over healthy streams. Each $\beta_c$ captures how a chain's timestamps systematically sit relative to the others: template age, typical propagation, pool habits. Over time these biases are learned, so the chains stop disagreeing (e.g. Dogecoin's ~28 s lag behind DigiByte becomes a known bias, not noise). A shared bias common to all chains is part of the definition.

- **Precision weights** come from each stream's timestamp noise $\sigma_c$. It starts from the preset and is learned from the data, but only downward or up to 2× the prior, so an attacker can't widen the gate.
- **Definition weights** $w_c$ (`weight = ...` per chain, default 1, split across substreams) decide whose consensus *defines* PoW time. This is where chain value belongs: a chain's weight is how far it can move the time scale.
- **Gating:** a block whose innovation exceeds $5\sigma$ is dropped (a single badly set miner clock).
- **Quarantine and rewind:** three gated blocks in a row quarantine a stream. The filter then **rewinds** to a checkpoint before the stream started drifting (detected as the last sign change of its smoothed innovation) and replays history without it, so an attacker who slowly ramps delays leaves no residue in the offset or frequency. A quarantined stream rejoins when it returns to its old bias, or after 24 h stable at a new one.
- **Last-hop latency:** round-trip times to each peer are measured with pings, and arrivals are corrected by half the RTT.
- **Boot:** chain-tip seeds (below) enter the same filter as wide measurements.
- **Rate mode** (block counts against target intervals, no timestamps at all) stays as the reference-free cross-check.

![dashboard demo](docs/dashboard-demo.png)

## Trust model

- **The user controls the peer list.** No DNS seeds and no hardcoded peers. Peers in the config are **pinned**: always connected, never replaced.
- **Discovered peers, kept in their place** (`peer_policy = "rotate"`, the default; `"fixed"` turns it off). The client keeps an address book per chain, filled from what peers gossip (`addr` messages, Monero's handshake peer list) and saved in the state file. A few extra slots (`extra_peers`, default 4) are filled from it at random, at most one connection per network group (/16 IPv4, /32 IPv6), and the longest-connected discovered peer is rotated out every `rotate_every` (30 min). Gossip can come from an attacker, so discovered peers only add to the pinned ones and never replace them.
- **Well-behaved peer.** We advertise no services and ask for no transactions. We answer pings, keep-alives and capability requests, and ask each peer for addresses once. A peer that drops us after a good session (busy nodes evict idle inbound peers) is rested for `evict_cooldown` (30 min) instead of being reconnected immediately. Failing addresses back off exponentially up to 6 h. Rotation spreads our small load across the network instead of parking on a few nodes.
- **Earliest arrival across peers.** A peer can delay a header but can't deliver it before it exists, so each header gets the minimum arrival time over all peers.
- **Delays can only slow the clock.** An attacker who controls your network can make the clock run slow. Making it run fast takes real hashpower.
- **Cross-chain rejection.** A chain whose estimate drifts away from the others by more than $k\sigma$ is dropped. In the simulation this stops a full eclipse attack on Kaspa (all peers delayed by up to 120 s) from moving the clock by more than about 1.5 s.
- PoW is **not verified** in v1 (planned).

## Chains (v1 set)

Kaspa, Ethereum Classic, Monero, Ergo, Dogecoin, Zcash, Bitcoin. That's seven chains on seven different hash algorithms. Merge-mined or multi-algorithm chains (LTC+DOGE, DigiByte's five algorithms) are handled as *groups that share hashrate*: their shot noise is independent, but their hashrate wander isn't.

## Simulator

```
cd sim
python3 powclock_sim.py --days 12 --out results
```

The simulator models hashrate random walks per algorithm group, difficulty tracking with a per-chain lag (Bitcoin retargets every 2016 blocks), Poisson block production, noisy header timestamps, per-peer latency, a local oscillator that is off by 50 ppm and 30 s and wanders, and an eclipse attack on Kaspa. It then runs both estimators over sliding windows. The chain parameters are rough characterizations, not protocol constants. See `CHAINS` and `GROUPS` in the script.

Latest run (`sim/results/summary.md`):

| window | rate mode, freq err | timestamp mode, freq err | timestamp mode, time err |
|---|---|---|---|
| 1 h | 5.1e-03 | 2.9e-05 | 0.40 s |
| 6 h | 2.4e-03 | 4.2e-06 | 0.40 s |
| 24 h | 1.4e-03 | 2.0e-06 | 0.38 s |
| 96 h | 3.7e-04 | 4.9e-06 | 0.27 s |

- Rate mode improves roughly as $1/\sqrt{W}$, and Kaspa alone gives almost all of it.
- Timestamp-mode frequency error is lowest at windows of about 6–24 h. Longer windows average over the oscillator's own wander.
- The roughly 0.4 s time bias is the mean peer latency. Arrival comes after mining, so it doesn't average out.

![error vs window](sim/results/error_vs_window.png)
![attack](sim/results/attack_timeseries.png)

## Running the daemon

Pure Go standard library, no dependencies. One static binary per platform.

### Installing Go

Building needs Go 1.21 or newer (check with `go version`). There are no other dependencies. If you'd rather not install Go, the test scripts fetch a prebuilt binary from the `binaries` branch.

**macOS**

```
brew install go
```

Or use the installer from https://go.dev/dl/.

**Linux (any distribution, official build)**

Distribution packages are often too old (Ubuntu 22.04 ships 1.18), so the official tarball is the safe choice:

```
V=$(curl -s 'https://go.dev/VERSION?m=text' | head -1)        # latest, e.g. go1.25.x
ARCH=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
curl -LO "https://go.dev/dl/$V.linux-$ARCH.tar.gz"
sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf "$V.linux-$ARCH.tar.gz"
echo 'export PATH=$PATH:/usr/local/go/bin' >> ~/.bashrc
export PATH=$PATH:/usr/local/go/bin
go version
```

On Ubuntu 24.04+ / Debian 13+, `sudo apt install golang-go` is new enough.

**Windows**

```
winget install GoLang.Go
```

Or use the MSI installer from https://go.dev/dl/. Open a new terminal afterwards.

**Then build:**

```
go build -o powclock ./cmd/powclock      # Windows: go build -o powclock.exe ./cmd/powclock
go test ./...
```

Quick start:

```
go build -o powclock ./cmd/powclock      # or: GOOS=windows GOARCH=amd64 go build ...
cp config.example.toml powclock.toml     # add your own peers
./powclock -presets                      # built-in chains and protocols
./powclock discover bitcoin              # find candidate peers (see below)
./powclock -config powclock.toml
```

It serves a local dashboard at **http://127.0.0.1:8077/**: a large PoW clock, the estimated error, the offset against your system clock (with history), per-stream estimates with rejections, connected peers (share of first arrivals, mean lag), and recent blocks. To see it without any network, run `./powclock -config demo.toml`, which uses synthetic chains including one that gets rejected.

Every minute it also prints the PoW-derived time, the local oscillator's frequency error in both modes, and a per-stream table showing which streams were rejected. It also appends every first-seen block to `arrivals.csv` for offline analysis.

### Fast start: seeding from chain tips

At boot the clock fetches each chain's current tip: Bitcoin-family chains catch up from the last tip stored in `powclock-state.json`, and Monero asks each peer for its tip block. The newest block's age when you connect is exponential with mean $T_c$, whatever moment you connect at, so each tip gives

$$t_{\text{now}} \approx \text{ts}_{\text{tip},c} + T_c, \qquad \sigma_c^2 \approx T_c^2 + \sigma_{\text{ts},c}^2$$

Combined across chains this gives an absolute time within about ±10–20 s in the first seconds. The dashboard shows it in blue as "seeded from chain tips", and live timestamp-mode data takes over as blocks arrive. On the very first run there is no stored tip, so Bitcoin-family chains wait for their first live block.

### Finding peers

`powclock discover <chain>` resolves the chain's DNS seeds, handshakes with up to 60 candidates, and flags peers whose height disagrees with the median or whose user agent matches a known-bad pattern (for example, Zcash fork nodes). It then prints a `[[chain]]` block with the fastest clean responders, at most one per /16 network. This is a one-off helper whose output you review. The running clock never uses DNS seeds. `-candidates a,b,c` adds your own addresses, and `-n` sets how many peers to suggest.

### Layout

```
cmd/powclock/            main + protocols.go (one blank import per protocol)
internal/chain/          plug-in boundary: Spec, Client, Announcement, registry, presets
internal/protocol/btcwire/  Bitcoin wire protocol (BTC, BCH, LTC, DOGE w/ AuxPoW, ZEC, DGB)
internal/protocol/levin/    Monero P2P (Levin framing + epee portable storage)
internal/protocol/sim/      synthetic chains for demos/tests (smallest example plug-in)
internal/discover/       opt-in peer discovery: DNS seeds -> probe -> vetted list
internal/peers/          connection manager: pinned + discovered peers, address book, rotation
internal/gui/            embedded web dashboard (/api/state JSON + one HTML page)
internal/status/         peer connection registry shared by protocols and GUI
internal/arrivals/       earliest arrival across peers, per-peer lag statistics
internal/estimator/      rate + timestamp estimators, k-sigma rejection (port of sim/)
internal/config/         TOML-subset loader, preset resolution
internal/localclock/     the oscillator being disciplined (monotonic clock)
```

Chains are plug and play: see [docs/ADDING_A_CHAIN.md](docs/ADDING_A_CHAIN.md). A Bitcoin-wire chain needs only config. A new protocol is one package plus one import line.

## Roadmap

1. ~~Simulator: settle the estimator.~~
2. ~~Go daemon core: plugin registry, config, arrival book, estimator, Bitcoin-wire protocol.~~ (Needs testing against live nodes.)
3. ~~Monero (Levin)~~, ~~peer discovery~~. Next: Kaspa (gRPC; first external dependency), Ergo, ETC (devp2p via go-ethereum).
4. PoW verification, robust (heavy-tailed) timestamp regression, a Kalman filter in place of fixed windows.
5. Live dashboard: convergence, error against the window, per-peer lag, attack detection.
