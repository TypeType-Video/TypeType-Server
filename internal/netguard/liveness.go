package netguard

import (
	"net/http"
	"time"
)

// Liveness gives up a connection that stopped answering. When the VPN moves to another server, the connections opened
// through the old one hang without an error, and closing the idle ones leaves out those with a call in flight: search
// and comments then waited on a dead connection until the proxy dropped it.
func Liveness() *http.HTTP2Config {
	return &http.HTTP2Config{SendPingTimeout: 10 * time.Second, PingTimeout: 5 * time.Second}
}
