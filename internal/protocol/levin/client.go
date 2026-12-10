// Package levin speaks Monero's P2P protocol (Levin framing + epee portable
// storage) as a minimal listening peer: handshake, answer keep-alives, and
// record new-block notifications.
//
// The handshake claims to be at the genesis block. Peers that already have
// our top block treat the connection as synchronized and relay new blocks to
// it, which is all the clock needs. We never request or serve chain data.
package levin

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/peers"
	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/status"
)

func init() { chain.Register("levin", newClient) }

const (
	levinSig      = 0x0101010101012101
	headerLen     = 33
	maxBody       = 32 << 20
	flagRequest   = 1
	flagResponse  = 2
	cmdHandshake  = 1001
	cmdTimedSync  = 1002
	cmdPing       = 1003
	cmdSupportFl  = 1007
	cmdNewBlock   = 2001
	cmdGetObjects = 2003
	cmdObjects    = 2004
	cmdFluffy     = 2008
	supportFluffy = 1
)

// Monero mainnet defaults; override in config for testnets or forks.
var (
	mainnetNetworkID = "1230f171610441611731008216a1a110"
	mainnetGenesis   = "418015bb9ae982a1975da7d79277c2705727a56894ba0fb246adaabb1f4632e3"
)

type message struct {
	expectReply bool
	command     uint32
	retCode     int32
	flags       uint32
	body        []byte
}

func writeMessage(w io.Writer, m message) error {
	var h [headerLen]byte
	binary.LittleEndian.PutUint64(h[0:], levinSig)
	binary.LittleEndian.PutUint64(h[8:], uint64(len(m.body)))
	if m.expectReply {
		h[16] = 1
	}
	binary.LittleEndian.PutUint32(h[17:], m.command)
	binary.LittleEndian.PutUint32(h[21:], uint32(m.retCode))
	binary.LittleEndian.PutUint32(h[25:], m.flags)
	binary.LittleEndian.PutUint32(h[29:], 1) // protocol version
	if _, err := w.Write(h[:]); err != nil {
		return err
	}
	_, err := w.Write(m.body)
	return err
}

func readMessage(r io.Reader) (message, error) {
	var h [headerLen]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return message{}, err
	}
	if binary.LittleEndian.Uint64(h[0:]) != levinSig {
		return message{}, errors.New("bad levin signature")
	}
	n := binary.LittleEndian.Uint64(h[8:])
	if n > maxBody {
		return message{}, fmt.Errorf("levin body too large: %d", n)
	}
	m := message{
		expectReply: h[16] != 0,
		command:     binary.LittleEndian.Uint32(h[17:]),
		retCode:     int32(binary.LittleEndian.Uint32(h[21:])),
		flags:       binary.LittleEndian.Uint32(h[25:]),
		body:        make([]byte, n),
	}
	_, err := io.ReadFull(r, m.body)
	return m, err
}

type client struct {
	spec      chain.Spec
	port      int
	networkID []byte
	genesis   []byte
	now       func() float64
}

func newClient(spec chain.Spec, now func() float64) (chain.Client, error) {
	c := &client{spec: spec, now: now, port: 18080}
	if v, ok := spec.Params["port"].(int64); ok {
		c.port = int(v)
	}
	nid, _ := spec.Params["network_id"].(string)
	if nid == "" {
		nid = mainnetNetworkID
	}
	gen, _ := spec.Params["genesis"].(string)
	if gen == "" {
		gen = mainnetGenesis
	}
	var err error
	if c.networkID, err = hex.DecodeString(nid); err != nil || len(c.networkID) != 16 {
		return nil, fmt.Errorf("levin %s: network_id must be 16 hex bytes", spec.Name)
	}
	if c.genesis, err = hex.DecodeString(gen); err != nil || len(c.genesis) != 32 {
		return nil, fmt.Errorf("levin %s: genesis must be 32 hex bytes", spec.Name)
	}
	return c, nil
}

// Addr normalizes host[:port] with the default port.
func (c *client) Addr(peer string) string {
	if _, _, err := net.SplitHostPort(peer); err != nil {
		return net.JoinHostPort(peer, strconv.Itoa(c.port))
	}
	return peer
}

func (c *client) payloadData() Section {
	return Section{
		"current_height":              U64(1),
		"cumulative_difficulty":       U64(1),
		"cumulative_difficulty_top64": U64(0),
		"top_id":                      c.genesis,
		"top_version":                 U8(1),
		"pruning_seed":                U32(0),
	}
}

func (c *client) handshakeBody() []byte {
	var pid [8]byte
	rand.Read(pid[:])
	return Encode(Section{
		"node_data": Section{
			"network_id":           c.networkID,
			"my_port":              U32(0), // not listening
			"rpc_port":             U16(0),
			"rpc_credits_per_hash": U32(0),
			"peer_id":              U64(binary.LittleEndian.Uint64(pid[:])),
			"support_flags":        U32(supportFluffy),
		},
		"payload_data": c.payloadData(),
	})
}

// handshake sends the request and waits for the response, answering any
// requests the peer interleaves. Returns the whole response.
func (c *client) handshake(conn net.Conn, br *bufio.Reader) (Section, error) {
	if err := writeMessage(conn, message{expectReply: true, command: cmdHandshake, flags: flagRequest, body: c.handshakeBody()}); err != nil {
		return nil, err
	}
	for {
		m, err := readMessage(br)
		if err != nil {
			return nil, err
		}
		if m.command == cmdHandshake && m.flags&flagResponse != 0 {
			if m.retCode < 0 {
				return nil, fmt.Errorf("handshake refused (code %d)", m.retCode)
			}
			return Decode(m.body)
		}
		c.answer(conn, m)
	}
}

// answer replies to requests that a peer expects us to answer.
func (c *client) answer(conn net.Conn, m message) {
	if !m.expectReply || m.flags&flagRequest == 0 {
		return
	}
	var body []byte
	switch m.command {
	case cmdTimedSync:
		body = Encode(Section{"payload_data": c.payloadData()})
	case cmdSupportFl:
		body = Encode(Section{"support_flags": U32(supportFluffy)})
	case cmdPing:
		body = Encode(Section{"status": "OK", "peer_id": U64(0)})
	default:
		body = Encode(Section{})
	}
	conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	writeMessage(conn, message{command: m.command, retCode: 1, flags: flagResponse, body: body})
}

// Run hands connection management to the peer manager; Session is one
// connection.
func (c *client) Run(ctx context.Context, out chan<- chain.Announcement) {
	peers.Run(ctx, c.spec, c, out)
}

// Session runs one connection: handshake, tip request, then listen.
func (c *client) Session(ctx context.Context, addr string, out chan<- chain.Announcement, learn func([]string), connected func()) error {
	d := net.Dialer{Timeout: 15 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	go func() { <-ctx.Done(); conn.Close() }()
	br := bufio.NewReader(conn)
	conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	hs, err := c.handshake(conn, br)
	if err != nil {
		return fmt.Errorf("handshake: %w", err)
	}
	pd := hs.Sub("payload_data")
	connected()
	if a := peerList(hs); len(a) > 0 {
		learn(a)
	}
	log.Printf("[%s] %s: connected, peer height %d", c.spec.Name, addr, pd.Uint("current_height"))
	status.Connected(c.spec.Name, addr, fmt.Sprintf("monerod, top version %d", pd.Uint("top_version")), int64(pd.Uint("current_height")))
	// Ask for the peer's tip block: its timestamp seeds the clock at boot.
	if top := pd.Bytes("top_id"); len(top) == 32 {
		writeMessage(conn, message{command: cmdGetObjects, flags: flagRequest,
			body: Encode(Section{"blocks": top, "prune": true})})
	}
	// Round-trip time via COMMAND_PING requests; arrivals are corrected by
	// half of it.
	var pingSent time.Time
	var rtt float64
	sendPing := func() {
		pingSent = time.Now()
		conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
		writeMessage(conn, message{expectReply: true, command: cmdPing, flags: flagRequest, body: Encode(Section{})})
	}
	sendPing()
	lastPing := time.Now()
	for {
		conn.SetReadDeadline(time.Now().Add(20 * time.Minute))
		m, err := readMessage(br)
		if err != nil {
			return err
		}
		local := c.now() - rtt/2
		if time.Since(lastPing) > time.Minute {
			sendPing()
			lastPing = time.Now()
		}
		if m.command == cmdPing && m.flags&flagResponse != 0 && !pingSent.IsZero() {
			rtt = status.SetRTT(c.spec.Name, addr, time.Since(pingSent).Seconds())
			pingSent = time.Time{}
			continue
		}
		status.Touch(c.spec.Name, addr)
		if chain.Debug {
			log.Printf("[%s] %s: <- command %d flags %d (%d bytes)", c.spec.Name, addr, m.command, m.flags, len(m.body))
		}
		switch m.command {
		case cmdObjects:
			if a, err := parseObjects(m.body); err == nil {
				a.Chain, a.Peer, a.Local, a.Seed = c.spec.Name, addr, local, true
				log.Printf("[%s] %s: tip %s age %s", c.spec.Name, addr, a.Hash, time.Since(a.Header.Timestamp).Round(time.Second))
				out <- a
			} else {
				log.Printf("[%s] %s: objects: %v", c.spec.Name, addr, err)
			}
		case cmdNewBlock, cmdFluffy:
			a, err := parseBlockNotify(m.body)
			if err != nil {
				log.Printf("[%s] %s: block notify: %v", c.spec.Name, addr, err)
				continue
			}
			a.Chain, a.Peer, a.Local = c.spec.Name, addr, local
			out <- a
		default:
			c.answer(conn, m)
		}
	}
}

// parseBlockNotify extracts height and header timestamp from a new-block
// notification. The block ID used here is sha256 of the block blob: identical
// for every peer relaying the same block, but NOT Monero's block hash
// (computing that needs Keccak and the transaction tree, which the clock
// doesn't need).
func parseBlockNotify(body []byte) (chain.Announcement, error) {
	s, err := Decode(body)
	if err != nil {
		return chain.Announcement{}, err
	}
	blob := s.Sub("b").Bytes("block")
	if len(blob) == 0 {
		return chain.Announcement{}, errors.New("no block blob")
	}
	h, err := parseBlockHeader(blob)
	if err != nil {
		return chain.Announcement{}, err
	}
	height := s.Uint("current_blockchain_height")
	id := sha256.Sum256(blob)
	h.Hash = fmt.Sprintf("h%d-%x", height, id[:8])
	return chain.Announcement{Hash: h.Hash, Header: h}, nil
}

// peerList extracts IPv4 peers from a handshake response's
// local_peerlist_new. m_ip holds the address in network byte order, so as a
// little-endian integer its lowest byte is the first octet.
func peerList(hs Section) []string {
	list, _ := hs["local_peerlist_new"].([]any)
	var out []string
	for _, x := range list {
		e, _ := x.(Section)
		adr := e.Sub("adr")
		if adr.Uint("type") != 1 { // 1 = IPv4
			continue
		}
		a := adr.Sub("addr")
		ip := a.Uint("m_ip")
		port := a.Uint("m_port")
		if port == 0 {
			continue
		}
		out = append(out, net.JoinHostPort(fmt.Sprintf("%d.%d.%d.%d", ip&0xff, ip>>8&0xff, ip>>16&0xff, ip>>24&0xff), strconv.FormatUint(port, 10)))
	}
	return out
}

// parseObjects reads a get-objects response (our tip request).
func parseObjects(body []byte) (chain.Announcement, error) {
	s, err := Decode(body)
	if err != nil {
		return chain.Announcement{}, err
	}
	blocks, _ := s["blocks"].([]any)
	if len(blocks) == 0 {
		return chain.Announcement{}, errors.New("no blocks in response")
	}
	entry, _ := blocks[len(blocks)-1].(Section)
	blob := entry.Bytes("block")
	if len(blob) == 0 {
		return chain.Announcement{}, errors.New("empty block entry")
	}
	h, err := parseBlockHeader(blob)
	if err != nil {
		return chain.Announcement{}, err
	}
	id := sha256.Sum256(blob)
	h.Hash = fmt.Sprintf("h%d-%x", s.Uint("current_blockchain_height"), id[:8])
	return chain.Announcement{Hash: h.Hash, Header: h}, nil
}

// parseBlockHeader reads major/minor version and timestamp (LEB128 varints).
func parseBlockHeader(blob []byte) (*chain.Header, error) {
	off := 0
	next := func() (uint64, error) {
		var v uint64
		for shift := uint(0); shift < 64; shift += 7 {
			if off >= len(blob) {
				return 0, errors.New("short block header")
			}
			b := blob[off]
			off++
			v |= uint64(b&0x7f) << shift
			if b < 0x80 {
				return v, nil
			}
		}
		return 0, errors.New("bad varint")
	}
	major, err := next()
	if err != nil {
		return nil, err
	}
	if _, err := next(); err != nil { // minor
		return nil, err
	}
	ts, err := next()
	if err != nil {
		return nil, err
	}
	return &chain.Header{Version: int32(major), Timestamp: time.Unix(int64(ts), 0).UTC()}, nil
}

// Probe handshakes and reports the peer's height.
func (c *client) Probe(ctx context.Context, peer string) (chain.PeerInfo, error) {
	addr := c.Addr(peer)
	info := chain.PeerInfo{Addr: addr, UserAgent: "monerod (levin has no user agent)"}
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return info, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	start := time.Now()
	hs, err := c.handshake(conn, bufio.NewReader(conn))
	if err != nil {
		return info, err
	}
	pd := hs.Sub("payload_data")
	info.RTT = time.Since(start)
	info.Height = int64(pd.Uint("current_height"))
	info.Protocol = int64(pd.Uint("top_version"))
	return info, nil
}
