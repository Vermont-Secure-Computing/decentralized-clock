package btcwire

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"log"
	"net"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/status"
)

func init() { chain.Register("btcwire", newClient) }

const (
	invBlock        = 2
	invWitnessBlock = 0x40000002
	userAgent       = "/decentralized-clock:0.1/"
)

type params struct {
	magic    uint32
	port     int
	version  int32
	parse    HeaderFormat
	maxDelay time.Duration
}

type client struct {
	spec chain.Spec
	p    params
	now  func() float64
}

func intParam(m map[string]any, k string) (int64, bool) {
	switch v := m[k].(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case float64:
		return int64(v), true
	}
	return 0, false
}

func newClient(spec chain.Spec, now func() float64) (chain.Client, error) {
	var p params
	m, ok := intParam(spec.Params, "magic")
	if !ok {
		return nil, fmt.Errorf("btcwire %s: magic is required", spec.Name)
	}
	p.magic = uint32(m)
	if v, ok := intParam(spec.Params, "port"); ok {
		p.port = int(v)
	}
	p.version = 70015
	if v, ok := intParam(spec.Params, "protocol_version"); ok {
		p.version = int32(v)
	}
	hf, _ := spec.Params["header_format"].(string)
	if hf == "" {
		hf = "bitcoin80"
	}
	if p.parse = headerFormats[hf]; p.parse == nil {
		return nil, fmt.Errorf("btcwire %s: unknown header_format %q", spec.Name, hf)
	}
	p.maxDelay = 5 * time.Minute
	return &client{spec: spec, p: p, now: now}, nil
}

func (c *client) Run(ctx context.Context, out chan<- chain.Announcement) {
	for _, peer := range c.spec.Peers {
		go c.peerLoop(ctx, c.addr(peer), out)
	}
	<-ctx.Done()
}

// peerLoop keeps one peer connected, reconnecting with backoff.
func (c *client) peerLoop(ctx context.Context, addr string, out chan<- chain.Announcement) {
	status.Register(c.spec.Name, addr)
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := c.session(ctx, addr, out)
		status.Disconnected(c.spec.Name, addr, err)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > 10*time.Minute {
			backoff = 5 * time.Second
		}
		log.Printf("[%s] %s: %v (retry in %s)", c.spec.Name, addr, err, backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > c.p.maxDelay {
			backoff = c.p.maxDelay
		}
	}
}

func (c *client) session(ctx context.Context, addr string, out chan<- chain.Announcement) error {
	d := net.Dialer{Timeout: 15 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	go func() { <-ctx.Done(); conn.Close() }()

	br := bufio.NewReader(conn)
	send := func(cmd string, payload []byte) error {
		conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
		return writeMsg(conn, c.p.magic, cmd, payload)
	}

	if err := send("version", c.versionPayload()); err != nil {
		return err
	}
	gotVersion, gotVerack := false, false
	for !(gotVersion && gotVerack) {
		conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		cmd, payload, err := readMsg(br, c.p.magic)
		if err != nil {
			return fmt.Errorf("handshake: %w", err)
		}
		switch cmd {
		case "version":
			gotVersion = true
			r := &reader{b: payload}
			proto := int32(r.u32())
			r.take(8 + 8 + 26 + 26 + 8)
			ua := string(r.varbytes())
			height := int64(int32(r.u32()))
			log.Printf("[%s] %s: connected, peer protocol %d %s height %d", c.spec.Name, addr, proto, ua, height)
			status.Connected(c.spec.Name, addr, fmt.Sprintf("%s (%d)", ua, proto), height)
			if err := send("verack", nil); err != nil {
				return err
			}
		case "verack":
			gotVerack = true
		}
	}
	send("sendheaders", nil) // ask for header announcements; harmless if unsupported

	for {
		// No block for a long time is suspicious; a ping keeps NATs open and
		// the read deadline catches dead peers.
		conn.SetReadDeadline(time.Now().Add(20 * time.Minute))
		cmd, payload, err := readMsg(br, c.p.magic)
		if err != nil {
			return err
		}
		local := c.now() // stamp as early as possible
		status.Touch(c.spec.Name, addr)
		if chain.Debug {
			log.Printf("[%s] %s: <- %s (%d bytes)", c.spec.Name, addr, cmd, len(payload))
		}
		switch cmd {
		case "ping":
			send("pong", payload)
		case "inv":
			for _, h := range parseInv(payload) {
				out <- chain.Announcement{Chain: c.spec.Name, Peer: addr, Hash: HashString(h), Local: local}
				// Empty locator + hashStop returns exactly that header.
				send("getheaders", getHeadersPayload(uint32(c.p.version), h))
			}
		case "headers":
			hs, err := c.parseHeaders(payload)
			if err != nil {
				log.Printf("[%s] %s: headers: %v", c.spec.Name, addr, err)
			}
			for _, h := range hs {
				out <- chain.Announcement{Chain: c.spec.Name, Peer: addr, Hash: h.Hash, Header: h, Local: local}
			}
		}
	}
}

func (c *client) versionPayload() []byte {
	var b bytes.Buffer
	le := func(v any) { binary.Write(&b, binary.LittleEndian, v) }
	le(c.p.version)
	le(uint64(0)) // services: none, we serve nothing
	le(time.Now().Unix())
	netAddr := func() {
		le(uint64(0))
		b.Write(make([]byte, 16))
		b.Write([]byte{0, 0})
	}
	netAddr() // addr_recv
	netAddr() // addr_from
	var nonce [8]byte
	rand.Read(nonce[:])
	b.Write(nonce[:])
	putVarint(&b, uint64(len(userAgent)))
	b.WriteString(userAgent)
	le(int32(0))   // start height
	b.WriteByte(0) // relay=false: we don't want transactions
	return b.Bytes()
}

func parseInv(p []byte) [][32]byte {
	r := &reader{b: p}
	n := r.varint()
	var out [][32]byte
	for i := uint64(0); i < n && r.err == nil; i++ {
		typ := r.u32()
		h := r.take(32)
		if r.err == nil && (typ == invBlock || typ == invWitnessBlock) {
			var x [32]byte
			copy(x[:], h)
			out = append(out, x)
		}
	}
	return out
}

func getHeadersPayload(version uint32, stop [32]byte) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, version)
	putVarint(&b, 0) // empty locator
	b.Write(stop[:])
	return b.Bytes()
}

func (c *client) parseHeaders(p []byte) ([]*chain.Header, error) {
	r := &reader{b: p}
	n := r.varint()
	var out []*chain.Header
	for i := uint64(0); i < n; i++ {
		h, err := c.p.parse(r)
		if err != nil {
			return out, err
		}
		r.varint() // tx count, always 0
		if r.err != nil {
			return out, r.err
		}
		out = append(out, h)
	}
	return out, nil
}
