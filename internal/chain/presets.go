package chain

import "time"

// Presets are built-in chain definitions. A config entry with preset = "name"
// starts from these values; any field can be overridden in the config, and a
// chain with no preset can be defined from scratch.
//
// Network constants below are from memory of each project's chainparams and
// should be checked against the node source before relying on them
// (marked VERIFY where least certain).
var Presets = map[string]Spec{
	"bitcoin": {
		Name: "bitcoin", Protocol: "btcwire", Group: "sha256",
		TargetInterval: 600 * time.Second, RateSysSigma: 0.02, TimestampSigma: 90,
		Params: map[string]any{"magic": int64(0xd9b4bef9), "port": int64(8333), "protocol_version": int64(70016), "header_format": "bitcoin80"},
	},
	"bitcoin-cash": {
		Name: "bitcoin-cash", Protocol: "btcwire", Group: "sha256",
		TargetInterval: 600 * time.Second, RateSysSigma: 0.01, TimestampSigma: 90,
		Params: map[string]any{"magic": int64(0xe8f3e1e3), "port": int64(8333), "protocol_version": int64(70015), "header_format": "bitcoin80"},
	},
	"litecoin": {
		Name: "litecoin", Protocol: "btcwire", Group: "scrypt",
		TargetInterval: 150 * time.Second, RateSysSigma: 0.02, TimestampSigma: 30,
		Params: map[string]any{"magic": int64(0xdbb6c0fb), "port": int64(9333), "protocol_version": int64(70015), "header_format": "bitcoin80"},
	},
	"dogecoin": {
		Name: "dogecoin", Protocol: "btcwire", Group: "scrypt",
		TargetInterval: 60 * time.Second, RateSysSigma: 0.005, TimestampSigma: 20,
		Params: map[string]any{"magic": int64(0xc0c0c0c0), "port": int64(22556), "protocol_version": int64(70015), "header_format": "auxpow80"},
	},
	"zcash": {
		Name: "zcash", Protocol: "btcwire", Group: "equihash",
		TargetInterval: 75 * time.Second, RateSysSigma: 0.005, TimestampSigma: 20,
		Params: map[string]any{"magic": int64(0x6427e924), "port": int64(8233), "protocol_version": int64(170120), "header_format": "zcash"}, // VERIFY protocol_version
	},
	"digibyte": {
		Name: "digibyte", Protocol: "btcwire", Group: "digibyte",
		TargetInterval: 15 * time.Second, RateSysSigma: 0.01, TimestampSigma: 20,
		Params: map[string]any{"magic": int64(0xdab6c3fa), "port": int64(12024), "protocol_version": int64(70017), "header_format": "bitcoin80"}, // VERIFY
		// Algorithm is encoded in version bits 9-11. VERIFY values against DigiByte's primitives/block.h.
		Substreams: []Substream{
			{Name: "scrypt", Mask: 0x0E00, Value: 0x0000, Group: "scrypt", TargetInterval: 75 * time.Second},
			{Name: "sha256", Mask: 0x0E00, Value: 0x0200, Group: "sha256", TargetInterval: 75 * time.Second},
			{Name: "skein", Mask: 0x0E00, Value: 0x0600, TargetInterval: 75 * time.Second},
			{Name: "qubit", Mask: 0x0E00, Value: 0x0800, TargetInterval: 75 * time.Second},
			{Name: "odocrypt", Mask: 0x0E00, Value: 0x0E00, TargetInterval: 75 * time.Second},
		},
	},
}
