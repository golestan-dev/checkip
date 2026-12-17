// Package ipscope classifies IP addresses that are not globally routable.
//
// The table follows the IANA special-purpose address registries
// (RFC 6890 and successors). Only ranges that matter for a lookup tool are
// listed; everything else is treated as a global address.
package ipscope

import "net/netip"

// entry is one row of the table: a prefix and the label reported for
// addresses inside it.
type entry struct {
	prefix netip.Prefix
	label  string
}

// Entries are matched in order and the first match wins, so a more specific
// prefix must come before the prefix that contains it.
var table = []entry{
	// IPv4
	{netip.MustParsePrefix("255.255.255.255/32"), "broadcast"},
	{netip.MustParsePrefix("0.0.0.0/8"), "unspecified"},
	{netip.MustParsePrefix("10.0.0.0/8"), "private"},
	{netip.MustParsePrefix("100.64.0.0/10"), "shared (CGNAT)"},
	{netip.MustParsePrefix("127.0.0.0/8"), "loopback"},
	{netip.MustParsePrefix("169.254.0.0/16"), "link-local"},
	{netip.MustParsePrefix("172.16.0.0/12"), "private"},
	{netip.MustParsePrefix("192.0.0.0/24"), "reserved"},
	{netip.MustParsePrefix("192.0.2.0/24"), "documentation"},
	{netip.MustParsePrefix("192.168.0.0/16"), "private"},
	{netip.MustParsePrefix("198.18.0.0/15"), "benchmarking"},
	{netip.MustParsePrefix("198.51.100.0/24"), "documentation"},
	{netip.MustParsePrefix("203.0.113.0/24"), "documentation"},
	{netip.MustParsePrefix("224.0.0.0/4"), "multicast"},
	{netip.MustParsePrefix("240.0.0.0/4"), "reserved"},

	// IPv6
	{netip.MustParsePrefix("::/128"), "unspecified"},
	{netip.MustParsePrefix("::1/128"), "loopback"},
	{netip.MustParsePrefix("100::/64"), "reserved"},
	{netip.MustParsePrefix("2001:2::/48"), "benchmarking"},
	{netip.MustParsePrefix("2001:db8::/32"), "documentation"},
	{netip.MustParsePrefix("3fff::/20"), "documentation"},
	{netip.MustParsePrefix("fc00::/7"), "private (ULA)"},
	{netip.MustParsePrefix("fe80::/10"), "link-local"},
	{netip.MustParsePrefix("ff00::/8"), "multicast"},
}

// Of returns a short label explaining why a is not a global address, such as
// "private" or "loopback". It returns "" for a global address, one that is
// worth looking up in a database.
//
// IPv4-mapped IPv6 addresses (::ffff:a.b.c.d) are classified as the IPv4
// address they carry, and an IPv6 zone is ignored. The zero Addr is reported
// as "invalid".
func Of(a netip.Addr) string {
	if !a.IsValid() {
		return "invalid"
	}
	a = a.WithZone("").Unmap()
	for _, e := range table {
		if e.prefix.Contains(a) {
			return e.label
		}
	}
	return ""
}

// IsGlobal reports whether a is a global address (see Of).
func IsGlobal(a netip.Addr) bool { return Of(a) == "" }
