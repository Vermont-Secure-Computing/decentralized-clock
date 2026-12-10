package levin

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
)

func TestStorageRoundTrip(t *testing.T) {
	in := Section{"a": U64(1 << 40), "b": U32(7), "s": []byte("xyz"), "o": Section{"n": U8(3)}, "big": U64(70000)}
	out, err := Decode(Encode(in))
	if err != nil {
		t.Fatal(err)
	}
	if out.Uint("a") != 1<<40 || out.Uint("b") != 7 || string(out.Bytes("s")) != "xyz" || out.Sub("o").Uint("n") != 3 {
		t.Fatalf("%v", out)
	}
}

func TestVarintSizes(t *testing.T) {
	for _, n := range []uint64{0, 63, 64, 16383, 16384, 1 << 29, 1 << 31} {
		var b bytes.Buffer
		putVarint(&b, n)
		d := &dec{b: b.Bytes()}
		got, err := d.varint()
		if err != nil || got != n {
			t.Fatalf("%d -> %d %v", n, got, err)
		}
	}
}

// Fake monerod: answers the handshake, sends a timed_sync request that the
// client must answer, then pushes a fluffy block.
func TestAgainstFakePeer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	// block blob: major=16, minor=16, timestamp=1765000000 (LEB128), then junk
	blob := []byte{16, 16}
	for v := uint64(1765000000); ; {
		b := byte(v & 0x7f)
		v >>= 7
		if v == 0 {
			blob = append(blob, b)
			break
		}
		blob = append(blob, b|0x80)
	}
	blob = append(blob, make([]byte, 40)...)
	answered := make(chan bool, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		m, err := readMessage(br)
		if err != nil || m.command != cmdHandshake {
			return
		}
		req, _ := Decode(m.body)
		if len(req.Sub("node_data").Bytes("network_id")) != 16 {
			return
		}
		writeMessage(conn, message{command: cmdHandshake, retCode: 1, flags: flagResponse,
			body: Encode(Section{"payload_data": Section{"current_height": U64(3500000), "top_id": make([]byte, 32)}})})
		if r, err := readMessage(br); err != nil || r.command != cmdGetObjects {
			return
		}
		writeMessage(conn, message{command: cmdObjects, flags: flagRequest,
			body: Encode(Section{"blocks": []Section{{"block": blob}}, "current_blockchain_height": U64(3500000)})})
		writeMessage(conn, message{expectReply: true, command: cmdTimedSync, flags: flagRequest, body: Encode(Section{})})
		for i := 0; i < 5; i++ { // skip our client's ping etc.
			r, err := readMessage(br)
			if err != nil {
				break
			}
			if r.command == cmdTimedSync && r.flags == flagResponse {
				answered <- true
				break
			}
		}
		writeMessage(conn, message{command: cmdFluffy, flags: flagRequest,
			body: Encode(Section{"b": Section{"block": blob}, "current_blockchain_height": U64(3500001)})})
		time.Sleep(time.Second)
	}()

	c, err := newClient(chain.Spec{Name: "xmr-test", Protocol: "levin", Peers: []string{ln.Addr().String()}, Params: map[string]any{}},
		func() float64 { return 1 })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out := make(chan chain.Announcement, 4)
	go c.Run(ctx, out)
	for _, wantSeed := range []bool{true, false} { // tip seed first, then the live block
		select {
		case a := <-out:
			if a.Seed != wantSeed || a.Header == nil || a.Header.Timestamp.Unix() != 1765000000 || a.Header.Version != 16 {
				t.Fatalf("seed=%v: %+v %+v", wantSeed, a, a.Header)
			}
		case <-ctx.Done():
			t.Fatal("timeout")
		}
	}
	select {
	case <-answered:
	default:
		t.Fatal("timed_sync not answered")
	}
}
