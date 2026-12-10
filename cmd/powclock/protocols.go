package main

// Every protocol package registers itself in init(). To add a protocol,
// write internal/protocol/<name>, call chain.Register there, and add one
// blank import here.
import (
	_ "github.com/Vermont-Secure-Computing/decentralized-clock/internal/protocol/btcwire"
	_ "github.com/Vermont-Secure-Computing/decentralized-clock/internal/protocol/levin"
	_ "github.com/Vermont-Secure-Computing/decentralized-clock/internal/protocol/sim"
)
