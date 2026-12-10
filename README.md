# decentralized-clock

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

## Trust model

- **The user controls the peer list.** No DNS seeds and no hardcoded peers.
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

## Roadmap

1. ~~Simulator: settle the estimator.~~
2. Go daemon: one static binary, a TOML config with the user's peers, and Bitcoin-wire chains (BTC, DOGE, ZEC) plus Kaspa (gRPC).
3. Monero (Levin), Ergo, ETC (devp2p via go-ethereum), DigiByte split by algorithm.
4. PoW verification, robust (heavy-tailed) timestamp regression, a Kalman filter in place of fixed windows.
5. Live dashboard: convergence, error against the window, per-peer lag, attack detection.
