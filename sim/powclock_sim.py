#!/usr/bin/env python3
"""
Decentralized PoW clock — simulator.

Simulates block production on several proof-of-work chains, the arrival of
block headers at a headers-only client through user-chosen peers, and a
local oscillator with an unknown frequency error and time offset. Then runs
the windowed estimators the real daemon will use and reports how well the
clock's frequency and time can be recovered as a function of the averaging
window.

Two estimators, kept separate on purpose:

  rate mode       uses only *arrival times* and each chain's target block
                  interval. Trusts nobody's clock, only the difficulty
                  controller's promise that mean interval -> target.

  timestamp mode  regresses the miner-written header timestamps against
                  local arrival times. This is a PoW-weighted consensus of
                  miners' clocks: far more precise, but it is "time as
                  miners report it" rather than time from first principles.

Model assumptions (all approximate, all tunable in CHAINS / GROUPS):
  * each hash-algorithm group has log-hashrate h_g(t) = random walk + drift
  * each chain's difficulty d_c(t) tracks h_g with its own lag (EMA with
    time constant tau), except Bitcoin which retargets every 2016 blocks
  * block rate  lambda_c(t) = exp(h_g - d_c) / T_c   (Poisson)
  * header timestamp = true mining time + Gaussian noise (per chain sigma)
  * arrival = mining time + min over peers of (latency + Exp(jitter))
  * local clock tau(t) = offset0 + (1 + y0) t + integrated frequency noise

Usage:  python3 powclock_sim.py --days 12 --out results/
"""
import argparse
import os
from dataclasses import dataclass, field

import numpy as np

DAY = 86400.0

# ---------------------------------------------------------------- config ---


@dataclass
class Group:
    """A pool of hashpower that moves together (one algorithm, or a merge-mined set)."""
    sigma_per_sqrt_day: float  # random-walk size of log-hashrate
    drift_per_day: float       # long-term growth of log-hashrate


@dataclass
class Chain:
    name: str
    T: float          # target block interval [s]
    group: str
    tau: float        # difficulty-tracking lag [s]; ignored if epoch_blocks
    ts_sigma: float   # header timestamp noise [s]
    epoch_blocks: int = 0  # >0 -> Bitcoin-style epoch retarget
    peers: list = field(default_factory=lambda: [(0.15, 0.3), (0.3, 0.8), (0.6, 2.0)])
    # peers: (fixed latency [s], mean extra jitter [s])


GROUPS = {
    "kheavyhash": Group(0.08, 0.001),
    "etchash":    Group(0.06, 0.001),
    "randomx":    Group(0.05, 0.001),
    "autolykos":  Group(0.10, 0.001),
    "scrypt":     Group(0.05, 0.001),
    "equihash":   Group(0.06, 0.001),
    "sha256":     Group(0.04, 0.001),
}

# Lags and timestamp noise are rough characterizations, not protocol constants.
CHAINS = [
    Chain("kaspa",    0.1,   "kheavyhash", tau=270,    ts_sigma=1.0),
    Chain("etc",      13.0,  "etchash",    tau=20000,  ts_sigma=1.0),
    Chain("monero",   120.0, "randomx",    tau=43200,  ts_sigma=30.0),
    Chain("ergo",     120.0, "autolykos",  tau=50000,  ts_sigma=10.0),
    Chain("dogecoin", 60.0,  "scrypt",     tau=240,    ts_sigma=20.0),
    Chain("zcash",    75.0,  "equihash",   tau=5000,   ts_sigma=20.0),
    Chain("bitcoin",  600.0, "sha256",     tau=0,      ts_sigma=90.0, epoch_blocks=2016),
]

WINDOWS_H = [1, 3, 6, 12, 24, 48, 96]

# ------------------------------------------------------------ simulation ---


def simulate_hashrate(rng, days, dt):
    n = int(days * DAY / dt) + 1
    t = np.arange(n) * dt
    h = {}
    for name, g in GROUPS.items():
        steps = rng.normal(0, g.sigma_per_sqrt_day * np.sqrt(dt / DAY), n)
        steps[0] = 0
        h[name] = np.cumsum(steps) + g.drift_per_day * t / DAY
    return t, h


def difficulty_track(chain, t, h, dt):
    """log-difficulty d(t), in the same units as h (so rate = exp(h-d)/T)."""
    d = np.empty_like(h)
    if chain.epoch_blocks:
        # Bitcoin: hold d fixed for 2016 blocks, then reset to the epoch's mean hashrate.
        d[0] = h[0]
        expected = 0.0
        start = 0
        for i in range(1, len(h)):
            d[i] = d[i - 1]
            expected += np.exp(h[i] - d[i]) * dt / chain.T
            if expected >= chain.epoch_blocks:
                d[i] = np.log(np.mean(np.exp(h[start:i + 1])))
                expected, start = 0.0, i
        return d
    a = dt / chain.tau
    d[0] = h[0]
    for i in range(1, len(h)):
        d[i] = d[i - 1] + a * (h[i - 1] - d[i - 1])
    return d


def simulate_chain(rng, chain, t, h, d, dt, attack=None):
    """Return (true mining time, header timestamp, true arrival time) per block."""
    lam = np.exp(h - d) / chain.T
    counts = rng.poisson(lam[:-1] * dt)
    mined = np.repeat(t[:-1], counts) + rng.uniform(0, dt, counts.sum())
    mined.sort()
    ts = mined + rng.normal(0, chain.ts_sigma, mined.size)
    delay = np.full(mined.size, np.inf)
    for lat, jit in chain.peers:
        delay = np.minimum(delay, lat + rng.exponential(jit, mined.size))
    if attack and attack["chain"] == chain.name:
        # Eclipse-style attack: every peer's delay ramps up linearly over the
        # attack window, then the attacker lets go.
        t0, t1, dmax = attack["t0"], attack["t1"], attack["max_delay"]
        on = (mined >= t0) & (mined < t1)
        delay[on] += dmax * (mined[on] - t0) / (t1 - t0)
    return mined, ts, mined + delay


def local_clock(rng, t_true, y0, offset0, rw_sigma_per_sqrt_day, grid_t):
    """Local oscillator reading for true times t_true."""
    dt = grid_t[1] - grid_t[0]
    dy = rng.normal(0, rw_sigma_per_sqrt_day * np.sqrt(dt / DAY), grid_t.size)
    y = y0 + np.cumsum(dy)
    phase = offset0 + grid_t + np.concatenate([[0], np.cumsum(y[:-1] * dt)])
    return np.interp(t_true, grid_t, phase), np.interp(t_true, grid_t, y)


# ------------------------------------------------------------- estimators ---


class ChainSeries:
    """Prefix sums over one chain's arrivals, so any window costs O(log n)."""

    def __init__(self, chain, arrival_local, ts):
        order = np.argsort(arrival_local)
        x = arrival_local[order]
        u = ts[order] - x  # detrended: timestamp minus local reading (small numbers)
        self.chain = chain
        self.x = x
        z = lambda a: np.concatenate([[0.0], np.cumsum(a)])
        self.Sx, self.Sxx = z(x), z(x * x)
        self.Su, self.Suu, self.Sxu = z(u), z(u * u), z(x * u)

    def window(self, x0, x1):
        i, j = np.searchsorted(self.x, [x0, x1])
        return i, j

    def rate(self, x0, x1, q_var):
        """Fractional frequency estimate from block count alone."""
        i, j = self.window(x0, x1)
        n = j - i
        W = x1 - x0
        if n < 2:
            return np.nan, np.inf
        y = W / (n * self.chain.T) - 1.0
        var = 1.0 / n + q_var
        return y, var

    def stamps(self, x0, x1):
        """Fit u = a + b x over the window; returns (y, var_y, err_now, var_err)."""
        i, j = self.window(x0, x1)
        n = j - i
        if n < 5:
            return np.nan, np.inf, np.nan, np.inf
        Sx, Sxx = self.Sx[j] - self.Sx[i], self.Sxx[j] - self.Sxx[i]
        Su, Suu, Sxu = self.Su[j] - self.Su[i], self.Suu[j] - self.Suu[i], self.Sxu[j] - self.Sxu[i]
        xm = Sx / n
        sxx = Sxx - Sx * xm
        b = (Sxu - xm * Su) / sxx
        a = Su / n - b * xm
        rss = max(Suu - Su * Su / n - b * (Sxu - xm * Su), 0.0)
        s2 = rss / (n - 2)
        # true time  t ~= x + a + b x   ->  dt/dx = 1 + b  ->  y = 1/(1+b) - 1
        y = 1.0 / (1.0 + b) - 1.0
        var_y = s2 / sxx
        corr_now = a + b * x1            # estimated (true - local) at window end
        var_now = s2 * (1.0 / n + (x1 - xm) ** 2 / sxx)
        return y, var_y, corr_now, var_now


def rate_noise_var(chain, W):
    """Variance that difficulty lag adds to a W-window rate estimate."""
    g = GROUPS[chain.group]
    q = g.sigma_per_sqrt_day ** 2 / DAY
    tau = chain.tau if not chain.epoch_blocks else chain.epoch_blocks * chain.T / 2
    return q * tau * tau / max(W, tau)


def combine(estimates, floor_var=0.0, k=5.0, robust=True):
    """Inverse-variance mean across chains, with iterative k-sigma rejection.

    floor_var is a systematic floor added to every chain (e.g. unmodelled peer
    latency), so one very precise chain cannot outvote all the others. The
    rejection step is what turns "earliest arrival across chains" into a
    defence: a chain whose peers are being delayed drifts away from the rest
    and gets dropped."""
    vals = np.array([e[0] for e in estimates])
    var = np.array([e[1] for e in estimates]) + floor_var
    ok = np.isfinite(vals) & np.isfinite(var)
    for _ in range(len(vals)):
        if not ok.any():
            return np.nan, np.inf
        w = 1.0 / var[ok]
        m = np.sum(w * vals[ok]) / w.sum()
        if not robust or ok.sum() < 3:
            break
        z = np.where(ok, np.abs(vals - m) / np.sqrt(var), 0.0)
        worst = np.argmax(z)
        if z[worst] < k:
            break
        ok[worst] = False
    return m, 1.0 / w.sum()


# ------------------------------------------------------------------- main ---


def run(days, seed, out, y0, offset0, attack_on):
    rng = np.random.default_rng(seed)
    dt = 10.0
    t, h = simulate_hashrate(rng, days, dt)
    grid = np.arange(0, days * DAY + 3600, 60.0)

    attack = None
    if attack_on:
        attack = dict(chain="kaspa", t0=0.70 * days * DAY, t1=0.80 * days * DAY, max_delay=120.0)

    series = []
    for c in CHAINS:
        d = difficulty_track(c, t, h[c.group], dt)
        mined, ts, arr = simulate_chain(rng, c, t, h[c.group], d, dt, attack)
        arr_local, _ = local_clock(np.random.default_rng(seed + 1), arr, y0, offset0, 2e-6, grid)
        series.append(ChainSeries(c, arr_local, ts))
        print(f"  {c.name:9s} {mined.size:>10,d} blocks  (expected {days*DAY/c.T:>12,.0f})")

    # Truth on the evaluation grid.
    eval_true = np.arange(5 * DAY if days > 6 else days * DAY / 2, days * DAY, 600.0)
    eval_local, y_true = local_clock(np.random.default_rng(seed + 1), eval_true, y0, offset0, 2e-6, grid)

    res = {"t": eval_true, "y_true": y_true, "offset_true": eval_local - eval_true}
    for Wh in WINDOWS_H:
        W = Wh * 3600.0
        yr, yt, off = [], [], []
        per_chain = {s.chain.name: [] for s in series}
        for xl in eval_local:
            r_est, s_est, o_est = [], [], []
            for s in series:
                r = s.rate(xl - W, xl, rate_noise_var(s.chain, W))
                r_est.append(r)
                per_chain[s.chain.name].append(r[0])
                y, vy, cn, vn = s.stamps(xl - W, xl)
                s_est.append((y, vy))
                o_est.append((cn, vn))
            yr.append(combine(r_est)[0])
            yt.append(combine(s_est, floor_var=(0.5 / W) ** 2)[0])
            off.append(-combine(o_est, floor_var=0.5 ** 2)[0])  # local - true, as estimated
        res[f"rate_{Wh}"] = np.array(yr)
        res[f"ts_{Wh}"] = np.array(yt)
        res[f"off_{Wh}"] = np.array(off)
        for k, v in per_chain.items():
            res[f"rate_{Wh}_{k}"] = np.array(v)
    os.makedirs(out, exist_ok=True)
    np.savez_compressed(os.path.join(out, "sim_results.npz"), **res)
    return res, attack


def rms(a):
    a = a[np.isfinite(a)]
    return np.sqrt(np.mean(a * a)) if a.size else np.nan


def report_and_plot(res, attack, out, days):
    import matplotlib
    matplotlib.use("Agg")
    import matplotlib.pyplot as plt

    mask = np.ones_like(res["t"], bool)
    if attack:
        mask = (res["t"] < attack["t0"]) | (res["t"] > attack["t1"] + 4 * DAY)

    yt = res["y_true"]
    lines = ["| window | rate mode, freq err | timestamp mode, freq err | timestamp mode, time err |",
             "|---|---|---|---|"]
    rate_rms, ts_rms, chain_rms = [], [], {c.name: [] for c in CHAINS}
    for Wh in WINDOWS_H:
        r = rms(res[f"rate_{Wh}"][mask] - yt[mask])
        s = rms(res[f"ts_{Wh}"][mask] - yt[mask])
        o = rms(res[f"off_{Wh}"][mask] - res["offset_true"][mask])
        rate_rms.append(r)
        ts_rms.append(s)
        for c in CHAINS:
            chain_rms[c.name].append(rms(res[f"rate_{Wh}_{c.name}"][mask] - yt[mask]))
        lines.append(f"| {Wh} h | {r:.2e} | {s:.2e} | {o:.2f} s |")
    table = "\n".join(lines)
    print(table)
    with open(os.path.join(out, "summary.md"), "w") as f:
        f.write(f"Simulated {days} days. RMS errors outside the attack window.\n\n" + table + "\n")

    # Figure 1: error vs window
    fig, ax = plt.subplots(figsize=(8, 5.5))
    Wd = np.array(WINDOWS_H) / 24
    for c in CHAINS:
        ax.loglog(Wd, chain_rms[c.name], lw=1, alpha=0.45, label=f"rate, {c.name} only")
    ax.loglog(Wd, rate_rms, "k-o", lw=2.5, label="rate mode, ensemble")
    ax.loglog(Wd, ts_rms, "-s", color="C3", lw=2.5, label="timestamp mode, ensemble")
    ax.axhline(abs(yt.mean()), color="gray", ls="--", lw=1)
    ax.text(Wd[0], abs(yt.mean()) * 1.15, "uncorrected local oscillator", color="gray", fontsize=9)
    ax.set_xlabel("averaging window [days]")
    ax.set_ylabel("RMS fractional frequency error")
    ax.set_title("PoW clock: frequency recovery vs. averaging window")
    ax.grid(True, which="both", alpha=0.3)
    ax.legend(fontsize=8, ncol=2)
    fig.tight_layout()
    fig.savefig(os.path.join(out, "error_vs_window.png"), dpi=130)

    # Figure 2: time series with attack
    Wh = 24
    fig, axs = plt.subplots(2, 1, figsize=(9, 6.5), sharex=True)
    td = res["t"] / DAY
    axs[0].plot(td, 1e6 * yt, "k", lw=1, label="true oscillator error")
    axs[0].plot(td, 1e6 * res[f"rate_{Wh}"], lw=1, label="rate-mode estimate (24 h)")
    axs[0].plot(td, 1e6 * res[f"ts_{Wh}"], lw=1, label="timestamp-mode estimate (24 h)")
    axs[0].set_ylabel("frequency error [ppm]")
    axs[0].legend(fontsize=8)
    axs[1].plot(td, res[f"off_{Wh}"] - res["offset_true"], color="C2", lw=1)
    axs[1].set_ylabel("time error, timestamp mode [s]")
    axs[1].set_xlabel("day")
    for a in axs:
        a.grid(alpha=0.3)
        if attack:
            a.axvspan(attack["t0"] / DAY, attack["t1"] / DAY, color="red", alpha=0.1)
    if attack:
        axs[0].set_title(f"Shaded: attacker delays all {attack['chain']} peers, ramping to "
                         f"{attack['max_delay']:.0f} s, then releases")
    fig.tight_layout()
    fig.savefig(os.path.join(out, "attack_timeseries.png"), dpi=130)


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--days", type=float, default=12)
    p.add_argument("--seed", type=int, default=1)
    p.add_argument("--y0", type=float, default=50e-6, help="local oscillator frequency error")
    p.add_argument("--offset0", type=float, default=30.0, help="local clock initial offset [s]")
    p.add_argument("--no-attack", action="store_true")
    p.add_argument("--out", default="results")
    a = p.parse_args()
    res, attack = run(a.days, a.seed, a.out, a.y0, a.offset0, not a.no_attack)
    report_and_plot(res, attack, a.out, a.days)
