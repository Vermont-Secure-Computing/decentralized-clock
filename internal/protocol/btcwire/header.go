package btcwire

import (
	"encoding/binary"
	"fmt"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
)

// HeaderFormat parses one header (plus any trailing per-format data) from a
// "headers" message entry. New Bitcoin-derived chains with an unusual header
// layout only need a new HeaderFormat registered here.
type HeaderFormat func(r *reader) (*chain.Header, error)

var headerFormats = map[string]HeaderFormat{
	"bitcoin80": parseBitcoin80,
	"auxpow80":  parseAuxPow80,
	"zcash":     parseZcash,
}

// RegisterHeaderFormat lets other packages add header layouts.
func RegisterHeaderFormat(name string, f HeaderFormat) { headerFormats[name] = f }

func header80(raw []byte) *chain.Header {
	return &chain.Header{
		Hash:      HashString(sha256d(raw)),
		Version:   int32(binary.LittleEndian.Uint32(raw[0:4])),
		Timestamp: time.Unix(int64(binary.LittleEndian.Uint32(raw[68:72])), 0).UTC(),
		Bits:      binary.LittleEndian.Uint32(raw[72:76]),
	}
}

func parseBitcoin80(r *reader) (*chain.Header, error) {
	raw := r.take(80)
	if r.err != nil {
		return nil, r.err
	}
	return header80(raw), nil
}

// parseAuxPow80: 80-byte header, followed by an AuxPoW proof when the version
// has the auxpow flag (merge-mined blocks, e.g. Dogecoin mined with Litecoin).
// The proof is skipped; the block hash is still sha256d of the 80 bytes.
func parseAuxPow80(r *reader) (*chain.Header, error) {
	raw := r.take(80)
	if r.err != nil {
		return nil, r.err
	}
	h := header80(raw)
	if uint32(h.Version)&0x100 != 0 {
		skipTx(r)     // parent coinbase transaction
		r.take(32)    // parent block hash
		skipBranch(r) // coinbase merkle branch
		skipBranch(r) // chain merkle branch
		r.take(80)    // parent block header
		if r.err != nil {
			return nil, fmt.Errorf("auxpow: %w", r.err)
		}
	}
	return h, nil
}

func skipBranch(r *reader) {
	n := r.varint()
	r.take(int(n) * 32)
	r.take(4)
}

func skipTx(r *reader) {
	r.take(4) // version
	nIn := r.varint()
	segwit := false
	if nIn == 0 { // segwit marker+flag
		r.take(1)
		segwit = true
		nIn = r.varint()
	}
	for i := uint64(0); i < nIn && r.err == nil; i++ {
		r.take(36)
		r.varbytes()
		r.take(4)
	}
	nOut := r.varint()
	for i := uint64(0); i < nOut && r.err == nil; i++ {
		r.take(8)
		r.varbytes()
	}
	if segwit {
		for i := uint64(0); i < nIn && r.err == nil; i++ {
			items := r.varint()
			for j := uint64(0); j < items && r.err == nil; j++ {
				r.varbytes()
			}
		}
	}
	r.take(4) // locktime
}

// parseZcash: version, prev, merkle, block commitments, time, bits, 32-byte
// nonce, Equihash solution. The block hash is sha256d over all of it.
func parseZcash(r *reader) (*chain.Header, error) {
	start := r.off
	fixed := r.take(4 + 32 + 32 + 32 + 4 + 4 + 32)
	r.varbytes()
	if r.err != nil {
		return nil, r.err
	}
	raw := r.b[start:r.off]
	return &chain.Header{
		Hash:      HashString(sha256d(raw)),
		Version:   int32(binary.LittleEndian.Uint32(fixed[0:4])),
		Timestamp: time.Unix(int64(binary.LittleEndian.Uint32(fixed[100:104])), 0).UTC(),
		Bits:      binary.LittleEndian.Uint32(fixed[104:108]),
	}, nil
}
