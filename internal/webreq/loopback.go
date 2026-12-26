package webreq

import (
	"net"
	"strings"
)

// Loopback reports whether host (a URL's, without a port; an IPv6 address with or without its
// brackets) is this machine: "localhost" in any case, or a loopback address. Nothing sits on the
// way to it, so plain http there is as good as https.
func Loopback(host string) bool {
	return strings.EqualFold(host, "localhost") || LoopbackAddr(host)
}

// LoopbackAddr is Loopback for an address alone: no name counts, since what a name leads to is the
// resolver's to say. For what jk wrote itself and sends a secret to.
func LoopbackAddr(host string) bool {
	ip := net.ParseIP(strings.TrimSuffix(strings.TrimPrefix(host, "["), "]"))
	return ip != nil && ip.IsLoopback()
}
