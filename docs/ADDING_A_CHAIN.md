# Adding a chain

There are three cases, from easiest to most work.

## 1. The chain speaks a protocol we already have: config only

Most Bitcoin-derived chains differ only in magic bytes, port, protocol version and header layout. Define the chain in your `powclock.toml`, with no code changes:

```toml
[[chain]]
name = "newcoin"
protocol = "btcwire"
group = "newcoin"            # chains sharing hashpower (merge-mined, same algo pool) share a group
target_interval = "120s"     # the difficulty controller's target
rate_sys_sigma = 0.01        # rough fractional rate wander from difficulty lag
magic = 0xd9b4bef9           # network magic, little-endian uint32
port = 1234
protocol_version = 70015
header_format = "bitcoin80"  # bitcoin80 | auxpow80 | zcash
peers = ["203.0.113.7"]
```

Any key the config loader doesn't recognize is passed to the protocol as a parameter, so protocols can grow new options without touching the config code.

If the chain mines with several algorithms that each have their own difficulty (like DigiByte), declare substreams so each becomes its own oscillator. See the `digibyte` preset in `internal/chain/presets.go`.

To ship it as a built-in, add an entry to `chain.Presets`.

## 2. Same protocol, new header layout: one function

Write a `btcwire.HeaderFormat` (it parses one header from a `headers` message entry and returns hash, version, timestamp and bits), then register it:

```go
btcwire.RegisterHeaderFormat("newlayout", parseNewLayout)
```

## 3. A new protocol: one package plus one import

1. Create `internal/protocol/<name>/`.
2. Implement one connection, and let the peer manager handle the rest. Implement `peers.Dialer`:

   ```go
   Session(ctx, addr string, out chan<- chain.Announcement, learn func([]string), connected func()) error
   Addr(peer string) string   // add the default port
   ```

   In `Session`, handshake, call `connected()`, pass any peer addresses the node shares to `learn`, stamp each message with `now()` the moment it arrives, and send an `Announcement` for every block. Send one with `Header` set once you have the header. Return when the connection ends or `ctx` is done. Then implement `chain.Client` as `Run(ctx, out) { peers.Run(ctx, spec, c, out) }`. Pinned and discovered peers, reconnects, cooldowns and rotation come for free.
3. Register a factory in `init()`:

   ```go
   func init() { chain.Register("name", newClient) }
   ```

4. Add a blank import in `cmd/powclock/protocols.go`.
5. Optional: implement `chain.Prober` (handshake, report height, user agent and RTT) so `powclock discover` works for it, and put `dns_seeds` in the preset's Params. `internal/protocol/levin` is a compact example of a complete non-Bitcoin protocol.

The arrival book (earliest across peers), the estimator, the k-sigma rejection and the CSV log all work automatically.

## Removing a chain

Set `enabled = false` on its config entry, or delete the entry.
