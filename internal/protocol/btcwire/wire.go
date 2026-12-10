// Package btcwire speaks the Bitcoin P2P wire protocol, which many PoW chains
// share with small variations (magic bytes, port, protocol version, header
// layout). Only what a headers-only clock needs is implemented:
// version/verack, ping/pong, sendheaders, inv, getheaders, headers.
package btcwire

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

const maxPayload = 32 << 20

func sha256d(b []byte) [32]byte {
	h := sha256.Sum256(b)
	return sha256.Sum256(h[:])
}

// HashString renders an internal-byte-order hash in conventional (reversed) hex.
func HashString(h [32]byte) string {
	var r [32]byte
	for i := range h {
		r[i] = h[31-i]
	}
	return hex.EncodeToString(r[:])
}

func writeMsg(w io.Writer, magic uint32, cmd string, payload []byte) error {
	var hdr [24]byte
	binary.LittleEndian.PutUint32(hdr[0:], magic)
	copy(hdr[4:16], cmd)
	binary.LittleEndian.PutUint32(hdr[16:], uint32(len(payload)))
	sum := sha256d(payload)
	copy(hdr[20:], sum[:4])
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func readMsg(r io.Reader, magic uint32) (string, []byte, error) {
	var hdr [24]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return "", nil, err
	}
	if got := binary.LittleEndian.Uint32(hdr[0:]); got != magic {
		return "", nil, fmt.Errorf("bad magic %08x", got)
	}
	cmd := string(bytes.TrimRight(hdr[4:16], "\x00"))
	n := binary.LittleEndian.Uint32(hdr[16:])
	if n > maxPayload {
		return "", nil, fmt.Errorf("payload too large: %d", n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return "", nil, err
	}
	sum := sha256d(payload)
	if !bytes.Equal(sum[:4], hdr[20:24]) {
		return "", nil, errors.New("bad checksum")
	}
	return cmd, payload, nil
}

// --- primitive readers ------------------------------------------------------

type reader struct {
	b   []byte
	off int
	err error
}

func (r *reader) take(n int) []byte {
	if r.err != nil {
		return nil
	}
	if n < 0 || r.off+n > len(r.b) {
		r.err = io.ErrUnexpectedEOF
		return nil
	}
	s := r.b[r.off : r.off+n]
	r.off += n
	return s
}

func (r *reader) u32() uint32 {
	b := r.take(4)
	if b == nil {
		return 0
	}
	return binary.LittleEndian.Uint32(b)
}

func (r *reader) u64() uint64 {
	b := r.take(8)
	if b == nil {
		return 0
	}
	return binary.LittleEndian.Uint64(b)
}

func (r *reader) varint() uint64 {
	b := r.take(1)
	if b == nil {
		return 0
	}
	switch b[0] {
	case 0xfd:
		x := r.take(2)
		if x == nil {
			return 0
		}
		return uint64(binary.LittleEndian.Uint16(x))
	case 0xfe:
		return uint64(r.u32())
	case 0xff:
		return r.u64()
	}
	return uint64(b[0])
}

func (r *reader) varbytes() []byte {
	n := r.varint()
	if n > maxPayload {
		r.err = errors.New("varbytes too long")
		return nil
	}
	return r.take(int(n))
}

func putVarint(buf *bytes.Buffer, n uint64) {
	switch {
	case n < 0xfd:
		buf.WriteByte(byte(n))
	case n <= 0xffff:
		buf.WriteByte(0xfd)
		binary.Write(buf, binary.LittleEndian, uint16(n))
	case n <= 0xffffffff:
		buf.WriteByte(0xfe)
		binary.Write(buf, binary.LittleEndian, uint32(n))
	default:
		buf.WriteByte(0xff)
		binary.Write(buf, binary.LittleEndian, n)
	}
}
