// localip_test.go tests address discovery with fake connections, plus one
// check against a real UDP socket on the loopback interface.

package localip

import (
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
)

// fakeConn is a connection that only knows its local address.
type fakeConn struct {
	net.Conn // nil; any method other than the two below would panic
	local    net.Addr
	closed   *bool
}

func (c fakeConn) LocalAddr() net.Addr { return c.local }
func (c fakeConn) Close() error        { *c.closed = true; return nil }

// answer returns a Dialer that records where it was asked to connect and
// reports local as the connection's address.
func answer(local net.Addr, gotNetwork, gotDest *string, closed *bool) Dialer {
	return func(network, address string) (net.Conn, error) {
		*gotNetwork, *gotDest = network, address
		return fakeConn{local: local, closed: closed}, nil
	}
}

// strAddr is a net.Addr with arbitrary text, to feed odd values to Find.
type strAddr string

func (strAddr) Network() string  { return "udp" }
func (s strAddr) String() string { return string(s) }

// TestFind covers both families and the cleanup of what the kernel reports.
func TestFind(t *testing.T) {
	cases := []struct {
		name, network, dest string
		local               net.Addr
		want                string
	}{
		{"v4", "udp4", "8.8.8.8:53", &net.UDPAddr{IP: net.ParseIP("192.168.1.23"), Port: 51000}, "192.168.1.23"},
		{"v6", "udp6", "[2001:4860:4860::8888]:53", &net.UDPAddr{IP: net.ParseIP("2001:db8::5"), Port: 51000}, "2001:db8::5"},
		{"zone dropped", "udp6", "[2001:4860:4860::8888]:53", &net.UDPAddr{IP: net.ParseIP("fe80::1"), Port: 1, Zone: "eth0"}, "fe80::1"},
		{"mapped unwrapped", "udp6", "[2001:4860:4860::8888]:53", strAddr("[::ffff:10.0.0.7]:5000"), "10.0.0.7"},
	}
	for _, tc := range cases {
		var network, dest string
		var closed bool
		got, err := Find(answer(tc.local, &network, &dest, &closed), tc.network)
		if err != nil || got != netip.MustParseAddr(tc.want) {
			t.Errorf("%s: Find = %v, %v; want %s", tc.name, got, err, tc.want)
		}
		if network != tc.network || dest != tc.dest {
			t.Errorf("%s: dialed %s %s, want %s %s", tc.name, network, dest, tc.network, tc.dest)
		}
		if !closed {
			t.Errorf("%s: connection was not closed", tc.name)
		}
	}
}

// TestFindErrors covers every way Find can fail.
func TestFindErrors(t *testing.T) {
	boom := errors.New("connect: network is unreachable")
	failing := func(string, string) (net.Conn, error) { return nil, boom }
	if _, err := Find(failing, "udp6"); !errors.Is(err, boom) {
		t.Errorf("dial error = %v, want %v", err, boom)
	}

	var closed bool
	var n, d string
	bad := []struct {
		name  string
		local net.Addr
		want  string
	}{
		{"nil address", nil, "no local address"},
		{"not an address", strAddr("garbage"), "cannot read local address"},
		{"unspecified v4", &net.UDPAddr{IP: net.IPv4zero, Port: 1}, "no usable local address"},
		{"unspecified v6", &net.UDPAddr{IP: net.IPv6unspecified, Port: 1}, "no usable local address"},
	}
	for _, tc := range bad {
		_, err := Find(answer(tc.local, &n, &d, &closed), "udp4")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to contain %q", tc.name, err, tc.want)
		}
	}

	if _, err := Find(failing, "tcp"); err == nil || !strings.Contains(err.Error(), "unsupported network") {
		t.Errorf("tcp: err = %v", err)
	}
}

// TestFindRealSocket runs Find against real UDP sockets, redirecting the probe
// to the loopback interface so no network is needed. It checks that a real
// *net.UDPAddr is read correctly.
func TestFindRealSocket(t *testing.T) {
	redirect := func(loopback string) Dialer {
		return func(network, _ string) (net.Conn, error) {
			return net.Dial(network, net.JoinHostPort(loopback, "9"))
		}
	}
	got, err := Find(redirect("127.0.0.1"), "udp4")
	if err != nil || got != netip.MustParseAddr("127.0.0.1") {
		t.Errorf("udp4 = %v, %v; want 127.0.0.1", got, err)
	}
	if got, err := Find(redirect("::1"), "udp6"); err != nil {
		t.Logf("IPv6 loopback unavailable here: %v", err)
	} else if got != netip.MustParseAddr("::1") {
		t.Errorf("udp6 = %v, want ::1", got)
	}
}
