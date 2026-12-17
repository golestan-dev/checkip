// Package localip finds this machine's own outgoing IP address.
//
// It asks the kernel which source address it would use to reach a well-known
// public address. That is done by "connecting" a UDP socket, which only
// consults the routing table: no packet is sent, so it works offline and
// leaves no trace on the network. The answer is the address of the interface
// that has the default route, which is what people mean by "my local IP".
package localip

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
)

// Dialer opens a connection; net.Dial has this shape. It is a parameter so
// tests can run without a network.
type Dialer func(network, address string) (net.Conn, error)

// Probe destinations. Nothing is ever sent to them; they only select a route.
const (
	probeV4 = "8.8.8.8:53"
	probeV6 = "[2001:4860:4860::8888]:53"
)

// Find returns the local source address for the given network, "udp4" or
// "udp6". It returns an error when there is no route for that family, which
// is normal on a machine without IPv6.
func Find(dial Dialer, network string) (netip.Addr, error) {
	var dest string
	switch network {
	case "udp4":
		dest = probeV4
	case "udp6":
		dest = probeV6
	default:
		return netip.Addr{}, fmt.Errorf("localip: unsupported network %q", network)
	}

	conn, err := dial(network, dest)
	if err != nil {
		return netip.Addr{}, err
	}
	defer conn.Close()

	local := conn.LocalAddr()
	if local == nil {
		return netip.Addr{}, errors.New("localip: connection has no local address")
	}
	ap, err := netip.ParseAddrPort(local.String())
	if err != nil {
		return netip.Addr{}, fmt.Errorf("localip: cannot read local address %q: %w", local, err)
	}
	// Drop any IPv6 zone and unwrap ::ffff:a.b.c.d; neither belongs in output.
	addr := ap.Addr().WithZone("").Unmap()
	if !addr.IsValid() || addr.IsUnspecified() {
		return netip.Addr{}, fmt.Errorf("localip: no usable local address (got %s)", addr)
	}
	return addr, nil
}
