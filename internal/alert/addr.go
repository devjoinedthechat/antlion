package alert

import "net/netip"

// blockedNets are the ranges an alert is never sent to with
// --block-private-sinks: everything that is not an ordinary public address.
var blockedNets = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8",      // "this network"
		"10.0.0.0/8",     // private
		"100.64.0.0/10",  // carrier-grade NAT, often reaches inside
		"127.0.0.0/8",    // loopback
		"169.254.0.0/16", // link-local, where cloud metadata lives
		"172.16.0.0/12",  // private
		"192.0.0.0/24",   // protocol assignments
		"192.168.0.0/16", // private
		"198.18.0.0/15",  // benchmarking
		"224.0.0.0/4",    // multicast
		"240.0.0.0/4",    // reserved, and broadcast
		"::/96",          // unspecified, loopback and old IPv4-compatible
		"64:ff9b:1::/48", // local-use NAT64
		"fc00::/7",       // unique local
		"fe80::/10",      // link-local
		"fec0::/10",      // old site-local
		"ff00::/8",       // multicast
		"100::/64",       // discard-only
		"2001:10::/28",   // ORCHID
		"2001:20::/28",   // ORCHIDv2
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

var (
	nat64  = netip.MustParsePrefix("64:ff9b::/96")
	sixTo4 = netip.MustParsePrefix("2002::/16")
)

// Blocked reports whether ip is an address --block-private-sinks refuses.
// An IPv6 address that carries an IPv4 one (IPv4-mapped, NAT64 or 6to4) is
// judged by the IPv4 address inside it, which is where it would lead.
func Blocked(ip netip.Addr) bool {
	ip = ip.WithZone("")
	if ip.Is4In6() {
		ip = ip.Unmap()
	}
	if ip.Is6() {
		b := ip.As16()
		switch {
		case nat64.Contains(ip):
			return Blocked(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
		case sixTo4.Contains(ip):
			return Blocked(netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}))
		}
	}
	if !ip.IsValid() {
		return true
	}
	for _, n := range blockedNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}
