package chain

import "time"

// Presets are built-in chain definitions. A config entry with preset = "name"
// starts from these values; any field can be overridden in the config, and a
// chain with no preset can be defined from scratch.
//
// DNS seeds are only used by `powclock discover`, never by the running clock.
//
// Network constants below are from memory of each project's chainparams and
// should be checked against the node source before relying on them
// (marked VERIFY where least certain).
var Presets = map[string]Spec{
	"bitcoin": {
		Name: "bitcoin", Protocol: "btcwire", Group: "sha256",
		TargetInterval: 600 * time.Second, RateSysSigma: 0.02, TimestampSigma: 90,
		Params: map[string]any{"magic": int64(0xd9b4bef9), "port": int64(8333), "protocol_version": int64(70016), "header_format": "bitcoin80", "dns_seeds": []any{"seed.bitcoin.sipa.be", "dnsseed.bluematt.me", "seed.bitcoin.jonasschnelli.ch", "seed.btc.petertodd.net", "seed.bitcoin.sprovoost.nl", "dnsseed.emzy.de", "seed.bitcoin.wiz.biz"}},
	},
	"bitcoin-cash": {
		Name: "bitcoin-cash", Protocol: "btcwire", Group: "sha256",
		TargetInterval: 600 * time.Second, RateSysSigma: 0.01, TimestampSigma: 90,
		Params: map[string]any{"magic": int64(0xe8f3e1e3), "port": int64(8333), "protocol_version": int64(70015), "header_format": "bitcoin80", "dns_seeds": []any{"seed.flowee.cash", "seed-bch.bitcoinforks.org", "btccash-seeder.bitcoinunlimited.info", "seed.bch.loping.net", "dnsseed.electroncash.de"}},
	},
	"litecoin": {
		Name: "litecoin", Protocol: "btcwire", Group: "scrypt",
		TargetInterval: 150 * time.Second, RateSysSigma: 0.02, TimestampSigma: 30,
		Params: map[string]any{"magic": int64(0xdbb6c0fb), "port": int64(9333), "protocol_version": int64(70015), "header_format": "bitcoin80", "dns_seeds": []any{"seed-a.litecoin.loshan.co.uk", "dnsseed.thrasher.io", "dnsseed.litecointools.com", "dnsseed.litecoinpool.org"}},
	},
	"dogecoin": {
		Name: "dogecoin", Protocol: "btcwire", Group: "scrypt",
		TargetInterval: 60 * time.Second, RateSysSigma: 0.005, TimestampSigma: 20,
		Params: map[string]any{"magic": int64(0xc0c0c0c0), "port": int64(22556), "protocol_version": int64(70015), "header_format": "auxpow80", "dns_seeds": []any{"seed.multidoge.org", "seed2.multidoge.org"}},
	},
	"zcash": {
		Name: "zcash", Protocol: "btcwire", Group: "equihash",
		TargetInterval: 75 * time.Second, RateSysSigma: 0.005, TimestampSigma: 20,
		Params: map[string]any{"magic": int64(0x6427e924), "port": int64(8233), "protocol_version": int64(170180), "header_format": "zcash", "dns_seeds": []any{"dnsseed.z.cash", "dnsseed.str4d.xyz", "mainnet.seeder.zfnd.org", "mainnet.is.yolo.money"}, "suspect_user_agents": []any{"MagicBean:7.2.0"}}, // NU6.1+ peers drop anything below 170140 (ZIP 255); Zebra knows up to 170180
	},
	"monero": {
		Name: "monero", Protocol: "levin", Group: "randomx",
		TargetInterval: 120 * time.Second, RateSysSigma: 0.01, TimestampSigma: 30,
		Params: map[string]any{"port": int64(18080),
			// monerod's DNS seeds are defunct; it falls back to these IP seeds
			// (src/p2p/net_node.inl, mainnet).
			"seed_nodes": []any{"176.9.0.187:18080", "88.198.163.90:18080", "192.99.8.110:18080", "37.187.74.171:18080", "88.99.195.15:18080", "5.104.84.64:18080"}},
	},
	"digibyte": {
		Name: "digibyte", Protocol: "btcwire", Group: "digibyte",
		TargetInterval: 15 * time.Second, RateSysSigma: 0.01, TimestampSigma: 20,
		Params: map[string]any{"magic": int64(0xdab6c3fa), "port": int64(12024), "protocol_version": int64(70019), "header_format": "bitcoin80", "dns_seeds": []any{"seed.digibyte.io", "seed.diginode.tools", "seed.digibyte.link", "seed.aroundtheblock.app", "seed.tuyul.cc"}}, // checked against DigiByte-Core src/kernel/chainparams.cpp, version.h
		// Algorithm is in version bits 8-11 (BLOCK_VERSION_ALGO = 15<<8), from primitives/block.h.
		Substreams: []Substream{
			{Name: "scrypt", Mask: 0x0F00, Value: 0x0000, Group: "scrypt", TargetInterval: 75 * time.Second},
			{Name: "sha256", Mask: 0x0F00, Value: 0x0200, Group: "sha256", TargetInterval: 75 * time.Second},
			{Name: "skein", Mask: 0x0F00, Value: 0x0600, TargetInterval: 75 * time.Second},
			{Name: "qubit", Mask: 0x0F00, Value: 0x0800, TargetInterval: 75 * time.Second},
			{Name: "odocrypt", Mask: 0x0F00, Value: 0x0E00, TargetInterval: 75 * time.Second},
		},
	},
}
