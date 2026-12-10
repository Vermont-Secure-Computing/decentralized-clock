package levin

// Minimal epee "portable storage" codec: the key/value binary format Monero
// uses for Levin message bodies.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
)

var storageSig = []byte{0x01, 0x11, 0x01, 0x01, 0x01, 0x01, 0x02, 0x01, 0x01}

const (
	tInt64  = 1
	tInt32  = 2
	tInt16  = 3
	tInt8   = 4
	tUint64 = 5
	tUint32 = 6
	tUint16 = 7
	tUint8  = 8
	tDouble = 9
	tString = 10
	tBool   = 11
	tObject = 12
	tArray  = 13
	fArray  = 0x80
)

// Section is a decoded object. Values are int64, uint64, float64, []byte,
// bool, Section, or []any.
type Section map[string]any

// Typed values for encoding (Go types alone are ambiguous about width).
type (
	U8  uint8
	U16 uint16
	U32 uint32
	U64 uint64
)

// ---- encoding

func Encode(s Section) []byte {
	var b bytes.Buffer
	b.Write(storageSig)
	encSection(&b, s)
	return b.Bytes()
}

func putVarint(b *bytes.Buffer, n uint64) {
	switch {
	case n <= 63:
		b.WriteByte(byte(n << 2))
	case n <= 16383:
		binary.Write(b, binary.LittleEndian, uint16(n<<2|1))
	case n <= 1073741823:
		binary.Write(b, binary.LittleEndian, uint32(n<<2|2))
	default:
		binary.Write(b, binary.LittleEndian, n<<2|3)
	}
}

func encSection(b *bytes.Buffer, s Section) {
	keys := make([]string, 0, len(s))
	for k := range s {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	putVarint(b, uint64(len(keys)))
	for _, k := range keys {
		b.WriteByte(byte(len(k)))
		b.WriteString(k)
		encValue(b, s[k])
	}
}

func encValue(b *bytes.Buffer, v any) {
	le := func(x any) { binary.Write(b, binary.LittleEndian, x) }
	switch x := v.(type) {
	case U8:
		b.WriteByte(tUint8)
		b.WriteByte(byte(x))
	case U16:
		b.WriteByte(tUint16)
		le(uint16(x))
	case U32:
		b.WriteByte(tUint32)
		le(uint32(x))
	case U64:
		b.WriteByte(tUint64)
		le(uint64(x))
	case bool:
		b.WriteByte(tBool)
		if x {
			b.WriteByte(1)
		} else {
			b.WriteByte(0)
		}
	case []byte:
		b.WriteByte(tString)
		putVarint(b, uint64(len(x)))
		b.Write(x)
	case string:
		encValue(b, []byte(x))
	case Section:
		b.WriteByte(tObject)
		encSection(b, x)
	case []Section:
		b.WriteByte(tObject | fArray)
		putVarint(b, uint64(len(x)))
		for _, s := range x {
			encSection(b, s)
		}
	default:
		panic(fmt.Sprintf("levin: cannot encode %T", v))
	}
}

// ---- decoding

type dec struct {
	b   []byte
	off int
}

var errShort = errors.New("levin: truncated storage")

func Decode(p []byte) (Section, error) {
	if len(p) < len(storageSig) || !bytes.Equal(p[:len(storageSig)], storageSig) {
		return nil, errors.New("levin: bad storage signature")
	}
	d := &dec{b: p, off: len(storageSig)}
	return d.section(0)
}

func (d *dec) take(n int) ([]byte, error) {
	if n < 0 || d.off+n > len(d.b) {
		return nil, errShort
	}
	s := d.b[d.off : d.off+n]
	d.off += n
	return s, nil
}

func (d *dec) varint() (uint64, error) {
	if d.off >= len(d.b) {
		return 0, errShort
	}
	size := 1 << (d.b[d.off] & 3)
	raw, err := d.take(size)
	if err != nil {
		return 0, err
	}
	var v uint64
	for i := size - 1; i >= 0; i-- {
		v = v<<8 | uint64(raw[i])
	}
	return v >> 2, nil
}

func (d *dec) section(depth int) (Section, error) {
	if depth > 32 {
		return nil, errors.New("levin: nesting too deep")
	}
	n, err := d.varint()
	if err != nil {
		return nil, err
	}
	s := Section{}
	for i := uint64(0); i < n; i++ {
		kl, err := d.take(1)
		if err != nil {
			return nil, err
		}
		k, err := d.take(int(kl[0]))
		if err != nil {
			return nil, err
		}
		t, err := d.take(1)
		if err != nil {
			return nil, err
		}
		v, err := d.value(t[0], depth)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		s[string(k)] = v
	}
	return s, nil
}

func (d *dec) value(t byte, depth int) (any, error) {
	if t&fArray != 0 {
		n, err := d.varint()
		if err != nil {
			return nil, err
		}
		if n > uint64(len(d.b)) {
			return nil, errShort
		}
		out := make([]any, 0, n)
		for i := uint64(0); i < n; i++ {
			v, err := d.value(t&^fArray, depth)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	}
	fixed := func(n int) (uint64, error) {
		raw, err := d.take(n)
		if err != nil {
			return 0, err
		}
		var v uint64
		for i := n - 1; i >= 0; i-- {
			v = v<<8 | uint64(raw[i])
		}
		return v, nil
	}
	switch t {
	case tInt64:
		v, err := fixed(8)
		return int64(v), err
	case tInt32:
		v, err := fixed(4)
		return int64(int32(v)), err
	case tInt16:
		v, err := fixed(2)
		return int64(int16(v)), err
	case tInt8:
		v, err := fixed(1)
		return int64(int8(v)), err
	case tUint64:
		return fixed(8)
	case tUint32:
		return fixed(4)
	case tUint16:
		return fixed(2)
	case tUint8:
		return fixed(1)
	case tDouble:
		v, err := fixed(8)
		return math.Float64frombits(v), err
	case tBool:
		v, err := fixed(1)
		return v != 0, err
	case tString:
		n, err := d.varint()
		if err != nil {
			return nil, err
		}
		return d.take(int(n))
	case tObject:
		return d.section(depth + 1)
	case tArray:
		t2, err := d.take(1)
		if err != nil {
			return nil, err
		}
		return d.value(t2[0]|fArray, depth)
	}
	return nil, fmt.Errorf("levin: unknown type %d", t)
}

// Helpers for reading decoded values.

func (s Section) Uint(k string) uint64 {
	switch v := s[k].(type) {
	case uint64:
		return v
	case int64:
		return uint64(v)
	}
	return 0
}

func (s Section) Bytes(k string) []byte { b, _ := s[k].([]byte); return b }

func (s Section) Sub(k string) Section { x, _ := s[k].(Section); return x }
