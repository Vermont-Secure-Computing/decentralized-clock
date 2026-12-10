package btcwire

import (
	"context"
	"net"
	"strconv"
	"time"

	"github.com/Vermont-Secure-Computing/decentralized-clock/internal/chain"
)

// Addr normalizes host[:port] with the chain's default port.
func (c *client) Addr(peer string) string {
	if _, _, err := net.SplitHostPort(peer); err != nil && c.p.port != 0 {
		return net.JoinHostPort(peer, strconv.Itoa(c.p.port))
	}
	return peer
}

// Probe performs a version handshake and reports what the peer says about itself.
func (c *client) Probe(ctx context.Context, peer string) (chain.PeerInfo, error) {
	addr := c.Addr(peer)
	info := chain.PeerInfo{Addr: addr}
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return info, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	start := time.Now()
	if err := writeMsg(conn, c.p.magic, "version", c.versionPayload()); err != nil {
		return info, err
	}
	for {
		cmd, p, err := readMsg(conn, c.p.magic)
		if err != nil {
			return info, err
		}
		if cmd != "version" {
			continue
		}
		info.RTT = time.Since(start)
		r := &reader{b: p}
		info.Protocol = int64(int32(r.u32()))
		r.take(8 + 8 + 26 + 26 + 8) // services, time, addr_recv, addr_from, nonce
		info.UserAgent = string(r.varbytes())
		info.Height = int64(int32(r.u32()))
		return info, r.err
	}
}
