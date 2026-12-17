// ipscope_test.go checks the scope table with addresses just inside and just
// outside every range.

package ipscope

import (
	"net/netip"
	"testing"
)

// TestOf checks the label for every special range and for addresses on both
// sides of each boundary, plus IPv4-mapped IPv6 addresses and zoned ones.
func TestOf(t *testing.T) {
	tests := []struct {
		ip   string
		want string
	}{
		// global addresses
		{"1.1.1.1", ""},
		{"8.8.8.8", ""},
		{"73.162.10.45", ""},
		{"2606:4700:4700::1111", ""},
		{"2601:647:4a00:1f2::7", ""},

		// IPv4 special ranges
		{"0.0.0.0", "unspecified"},
		{"0.1.2.3", "unspecified"},
		{"10.0.0.1", "private"},
		{"192.168.1.23", "private"},
		{"127.0.0.1", "loopback"},
		{"127.255.255.254", "loopback"},
		{"169.254.1.1", "link-local"},
		{"203.0.113.7", "documentation"},
		{"192.0.2.1", "documentation"},
		{"198.51.100.9", "documentation"},
		{"224.0.0.1", "multicast"},
		{"239.255.255.250", "multicast"},
		{"240.0.0.1", "reserved"},
		{"255.255.255.255", "broadcast"},

		// range boundaries
		{"9.255.255.255", ""},
		{"11.0.0.0", ""},
		{"172.15.255.255", ""},
		{"172.16.0.0", "private"},
		{"172.31.255.255", "private"},
		{"172.32.0.0", ""},
		{"192.167.255.255", ""},
		{"192.169.0.0", ""},
		{"100.63.255.255", ""},
		{"100.64.0.0", "shared (CGNAT)"},
		{"100.127.255.255", "shared (CGNAT)"},
		{"100.128.0.0", ""},
		{"198.17.255.255", ""},
		{"198.18.0.1", "benchmarking"},
		{"198.19.255.255", "benchmarking"},
		{"198.20.0.0", ""},
		{"223.255.255.255", ""},

		// IPv6 special ranges
		{"::", "unspecified"},
		{"::1", "loopback"},
		{"fd12:3456::1", "private (ULA)"},
		{"fc00::", "private (ULA)"},
		{"fdff:ffff:ffff:ffff:ffff:ffff:ffff:ffff", "private (ULA)"},
		{"fe80::1", "link-local"},
		{"febf::1", "link-local"},
		{"fec0::1", ""}, // deprecated site-local, outside fe80::/10
		{"2001:db8::1", "documentation"},
		{"2001:db9::1", ""},
		{"3fff::1", "documentation"},
		{"3fff:1000::1", ""},
		{"ff02::1", "multicast"},
		{"2001:2::1", "benchmarking"},

		// IPv4-mapped IPv6 takes the scope of the embedded IPv4 address
		{"::ffff:192.168.1.1", "private"},
		{"::ffff:127.0.0.1", "loopback"},
		{"::ffff:8.8.8.8", ""},

		// zones are ignored
		{"fe80::1%eth0", "link-local"},
	}
	for _, tt := range tests {
		t.Run(tt.ip, func(t *testing.T) {
			a, err := netip.ParseAddr(tt.ip)
			if err != nil {
				t.Fatalf("bad test address %q: %v", tt.ip, err)
			}
			if got := Of(a); got != tt.want {
				t.Errorf("Of(%s) = %q, want %q", tt.ip, got, tt.want)
			}
			if got, want := IsGlobal(a), tt.want == ""; got != want {
				t.Errorf("IsGlobal(%s) = %v, want %v", tt.ip, got, want)
			}
		})
	}
}

// TestOfInvalid checks the zero Addr, which must never be reported as global.
func TestOfInvalid(t *testing.T) {
	if got := Of(netip.Addr{}); got != "invalid" {
		t.Errorf("Of(zero Addr) = %q, want %q", got, "invalid")
	}
	if IsGlobal(netip.Addr{}) {
		t.Error("IsGlobal(zero Addr) = true, want false")
	}
}

// The table is matched first-wins, so every prefix must be in canonical
// (masked) form and no prefix may be shadowed by an earlier, broader one.
func TestTableSanity(t *testing.T) {
	for i, e := range table {
		if e.prefix != e.prefix.Masked() {
			t.Errorf("table[%d] %s is not in canonical form (want %s)", i, e.prefix, e.prefix.Masked())
		}
		if e.label == "" {
			t.Errorf("table[%d] %s has an empty label", i, e.prefix)
		}
		for j := 0; j < i; j++ {
			prev := table[j].prefix
			if prev.Contains(e.prefix.Addr()) && prev.Bits() <= e.prefix.Bits() {
				t.Errorf("table[%d] %s is shadowed by table[%d] %s", i, e.prefix, j, prev)
			}
		}
	}
}
