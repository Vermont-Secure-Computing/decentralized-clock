package btcwire

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"strconv"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/peers"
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

// Run hands connection management to the peer manager (pinned peers,
// discovered peers, rotation); Session below is one connection.
func (c *client) Run(ctx context.Context, out chan<- chain.Announcement) {
	peers.Run(ctx, c.spec, c, out)
}

// Session runs one connection: handshake, catch-up, then listen.
func (c *client) Session(ctx context.Context, addr string, out chan<- chain.Announcement, learn func([]string), connected func()) error {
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
	connected()
	// Ask once for peer addresses, to keep an address book of other nodes
	// (used only for the extra, rotating slots; see internal/peers).
	send("getaddr", nil)

	// Catch up from the last known tip (state file) to learn the current tip,
	// which seeds the clock at boot. Without a stored tip we just wait for
	// the first live announcement.
	catchUp, batches := false, 0
	if loc, ok := parseHash(c.spec.ResumeHash); ok {
		send("getheaders", locatorPayload(uint32(c.p.version), loc))
		catchUp = true
	}

	// Round-trip time to this peer: arrivals are corrected by half of it, the
	// one piece of propagation delay we can measure ourselves.
	var pingNonce [8]byte
	var pingSent time.Time
	var rtt float64
	sendPing := func() {
		rand.Read(pingNonce[:])
		pingSent = time.Now()
		send("ping", pingNonce[:])
	}
	sendPing()
	lastPing := time.Now()

	for {
		// The read deadline catches dead peers.
		conn.SetReadDeadline(time.Now().Add(20 * time.Minute))
		cmd, payload, err := readMsg(br, c.p.magic)
		if err != nil {
			return err
		}
		local := c.now() - rtt/2 // stamp as early as possible, less the last hop
		if time.Since(lastPing) > time.Minute {
			sendPing()
			lastPing = time.Now()
		}
		status.Touch(c.spec.Name, addr)
		if chain.Debug {
			log.Printf("[%s] %s: <- %s (%d bytes)", c.spec.Name, addr, cmd, len(payload))
		}
		switch cmd {
		case "ping":
			send("pong", payload)
		case "addr":
			if a := parseAddr(payload); len(a) > 0 {
				learn(a)
			}
		case "pong":
			if len(payload) == 8 && bytes.Equal(payload, pingNonce[:]) && !pingSent.IsZero() {
				rtt = status.SetRTT(c.spec.Name, addr, time.Since(pingSent).Seconds())
			}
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
			if catchUp {
				// The first headers reply answers our catch-up request.
				if len(hs) > 0 && c.spec.ResumeTime > 0 && hs[0].Timestamp.Unix() < c.spec.ResumeTime-86400 {
					// Peer didn't know our stored tip and started from genesis.
					log.Printf("[%s] %s: stored tip unknown to peer, skipping catch-up", c.spec.Name, addr)
					catchUp = false
					continue
				}
				if len(hs) == 2000 && batches < 20 {
					batches++
					last, _ := parseHash(hs[len(hs)-1].Hash)
					send("getheaders", locatorPayload(uint32(c.p.version), last))
					continue
				}
				catchUp = false
				if len(hs) == 0 && c.spec.ResumeTime > 0 {
					// Nothing newer: the stored tip is still the tip.
					h := &chain.Header{Hash: c.spec.ResumeHash, Timestamp: time.Unix(c.spec.ResumeTime, 0)}
					out <- chain.Announcement{Chain: c.spec.Name, Peer: addr, Hash: h.Hash, Header: h, Local: local, Seed: true}
				}
				if len(hs) > 0 && len(hs) < 2000 {
					tip := hs[len(hs)-1]
					log.Printf("[%s] %s: caught up %d header(s), tip %s age %s", c.spec.Name, addr,
						batches*2000+len(hs), tip.Hash[:16], time.Since(tip.Timestamp).Round(time.Second))
					out <- chain.Announcement{Chain: c.spec.Name, Peer: addr, Hash: tip.Hash, Header: tip, Local: local, Seed: true}
				}
				continue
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

// parseAddr reads a legacy "addr" message: up to 1000 entries of
// time(4) services(8) ip(16, IPv4-mapped for v4) port(2, big-endian).
func parseAddr(p []byte) []string {
	r := &reader{b: p}
	n := r.varint()
	if n > 1000 {
		return nil
	}
	var out []string
	for i := uint64(0); i < n && r.err == nil; i++ {
		r.take(4 + 8)
		ip := r.take(16)
		pb := r.take(2)
		if r.err != nil {
			break
		}
		port := int(pb[0])<<8 | int(pb[1])
		out = append(out, net.JoinHostPort(net.IP(ip).String(), strconv.Itoa(port)))
	}
	return out
}

// parseHash turns a display-hex hash into internal byte order.
func parseHash(s string) ([32]byte, bool) {
	var h [32]byte
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != 32 {
		return h, false
	}
	for i := range b {
		h[i] = b[31-i]
	}
	return h, true
}

// locatorPayload: getheaders with a one-hash locator and no stop hash,
// returning up to 2000 headers after loc.
func locatorPayload(version uint32, loc [32]byte) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, version)
	putVarint(&b, 1)
	b.Write(loc[:])
	b.Write(make([]byte, 32))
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
