package btcwire

import (
	"bytes"
	"context"
	"encoding/hex"
	"net"
	"testing"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
)

// Bitcoin genesis block header.
const genesisHex = "01000000" + "0000000000000000000000000000000000000000000000000000000000000000" +
	"3ba3edfd7a7b12b27ac72c3e67768f617fc81bc3888a51323a9fb8aa4b1e5e4a" +
	"29ab5f49" + "ffff001d" + "1dac2b7c"
const genesisHash = "000000000019d6689c085ae165831e934ff763ae46a2a6c172b3f1b60a8ce26f"

func genesis(t *testing.T) []byte {
	b, err := hex.DecodeString(genesisHex)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestGenesisHeader(t *testing.T) {
	h, err := parseBitcoin80(&reader{b: genesis(t)})
	if err != nil {
		t.Fatal(err)
	}
	if h.Hash != genesisHash {
		t.Fatalf("hash %s", h.Hash)
	}
	if h.Timestamp.Unix() != 1231006505 || h.Bits != 0x1d00ffff || h.Version != 1 {
		t.Fatalf("fields %+v", h)
	}
}

func TestMessageRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	if err := writeMsg(&buf, 0xd9b4bef9, "ping", []byte{1, 2, 3, 4, 5, 6, 7, 8}); err != nil {
		t.Fatal(err)
	}
	cmd, p, err := readMsg(&buf, 0xd9b4bef9)
	if err != nil || cmd != "ping" || len(p) != 8 {
		t.Fatalf("%q %v %v", cmd, p, err)
	}
}

// TestAgainstFakePeer runs the real client against a minimal fake node:
// handshake, block inv, getheaders with empty locator, headers reply.
func TestAgainstFakePeer(t *testing.T) {
	const magic = 0xd9b4bef9
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	hdr := genesis(t)
	var stopHash [32]byte
	hh := sha256d(hdr)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		writeMsg(conn, magic, "version", make([]byte, 86))
		writeMsg(conn, magic, "verack", nil)
		inv := append([]byte{1, 2, 0, 0, 0}, hh[:]...)
		for {
			cmd, p, err := readMsg(conn, magic)
			if err != nil {
				return
			}
			switch cmd {
			case "verack":
				writeMsg(conn, magic, "inv", inv)
			case "getheaders":
				copy(stopHash[:], p[len(p)-32:])
				writeMsg(conn, magic, "headers", append(append([]byte{1}, hdr...), 0))
			}
		}
	}()

	spec := chain.Spec{Name: "btc-test", Protocol: "btcwire", Peers: []string{ln.Addr().String()},
		Params: map[string]any{"magic": int64(magic), "header_format": "bitcoin80"}}
	c, err := newClient(spec, func() float64 { return float64(time.Now().UnixNano()) / 1e9 })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out := make(chan chain.Announcement, 8)
	go c.Run(ctx, out)

	var gotInv, gotHeader bool
	for !(gotInv && gotHeader) {
		select {
		case a := <-out:
			if a.Hash != genesisHash {
				t.Fatalf("hash %s", a.Hash)
			}
			if a.Header == nil {
				gotInv = true
			} else {
				gotHeader = true
			}
		case <-ctx.Done():
			t.Fatalf("timeout: inv=%v header=%v", gotInv, gotHeader)
		}
	}
	if stopHash != hh {
		t.Fatal("getheaders did not ask for the announced hash")
	}
}

// Catch-up: with a stored tip, the client asks for headers after it and
// reports the newest one as a Seed announcement.
func TestCatchUpSeed(t *testing.T) {
	const magic = 0xd9b4bef9
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	hdr := genesis(t)
	// a "newer" header: genesis with a later timestamp
	newer := append([]byte(nil), hdr...)
	newer[68], newer[69], newer[70], newer[71] = 0x00, 0x00, 0x60, 0x49
	gotLocator := make(chan [32]byte, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		writeMsg(conn, magic, "version", make([]byte, 86))
		writeMsg(conn, magic, "verack", nil)
		for {
			cmd, p, err := readMsg(conn, magic)
			if err != nil {
				return
			}
			if cmd == "getheaders" && len(p) >= 4+1+64 && p[4] == 1 {
				var loc [32]byte
				copy(loc[:], p[5:37])
				gotLocator <- loc
				msg := []byte{2}
				msg = append(append(msg, hdr...), 0)
				msg = append(append(msg, newer...), 0)
				writeMsg(conn, magic, "headers", msg)
			}
		}
	}()
	spec := chain.Spec{Name: "btc-test", Protocol: "btcwire", Peers: []string{ln.Addr().String()},
		ResumeHash: genesisHash, ResumeTime: 1231006505,
		Params: map[string]any{"magic": int64(magic), "header_format": "bitcoin80"}}
	c, err := newClient(spec, func() float64 { return 1 })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out := make(chan chain.Announcement, 8)
	go c.Run(ctx, out)
	select {
	case a := <-out:
		if !a.Seed || a.Header.Timestamp.Unix() != int64(0x49600000) {
			t.Fatalf("want seed of newest header, got %+v %+v", a, a.Header)
		}
	case <-ctx.Done():
		t.Fatal("timeout")
	}
	if loc := <-gotLocator; HashString(loc) != genesisHash {
		t.Fatalf("locator %s", HashString(loc))
	}
}

func TestParseAddr(t *testing.T) {
	p := []byte{2}
	entry := func(ip []byte, port int) []byte {
		b := make([]byte, 12)
		b = append(b, ip...)
		return append(b, byte(port>>8), byte(port))
	}
	v4 := append(make([]byte, 10), 0xff, 0xff, 8, 8, 4, 4)
	v6 := []byte{0x20, 0x01, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}
	p = append(p, entry(v4, 8333)...)
	p = append(p, entry(v6, 18333)...)
	got := parseAddr(p)
	if len(got) != 2 || got[0] != "8.8.4.4:8333" || got[1] != "[2001:db8::1]:18333" {
		t.Fatalf("%v", got)
	}
}
