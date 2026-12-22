// Package tunnel is the zen-tunnel connector: it keeps one outbound control connection to a
// Zenera tunnel server per service and opens a stream for every agent connection.
//
// Protocol (see PROTOCOL.md): HTTP/1.1 Upgrade "zen-tunnel", protocol 1, Bearer connector token.
//   - GET /v1/connect: newline-delimited JSON. Server: hello, open, ping, bye. Connector: pong, failed.
//   - GET /v1/stream/<id>: raw bytes after 101, for one "open".
package tunnel

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"
)

// Protocol is the wire protocol version this connector speaks (Zen-Tunnel-Protocol header).
const Protocol = "1"

// Target is a host:port in the connector's own network.
type Target struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

func (t Target) String() string {
	return net.JoinHostPort(t.Host, fmt.Sprint(t.Port))
}

type message struct {
	Type    string  `json:"type"`
	Service string  `json:"service,omitempty"`
	Target  *Target `json:"target,omitempty"`
	PingMs  int     `json:"pingMs,omitempty"`
	Stream  string  `json:"stream,omitempty"`
	Reason  string  `json:"reason,omitempty"`
}

func encode(m message) []byte {
	b, _ := json.Marshal(m)
	return append(b, '\n')
}

// Unsafe reports targets the connector never dials, whatever the server asks: cloud metadata
// and link-local addresses, which would hand out the host's cloud credentials.
func Unsafe(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	if h == "metadata" || h == "metadata.google.internal" || h == "metadata.azure.internal" {
		return true
	}
	ip := net.ParseIP(h)
	if ip == nil {
		return false
	}
	return ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() ||
		ip.Equal(net.ParseIP("100.100.100.200")) || ip.Equal(net.ParseIP("fd00:ec2::254"))
}
