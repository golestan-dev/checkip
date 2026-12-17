// Package publicip finds this machine's public IP address by asking a plain
// HTTP(S) "what is my IP" service.
//
// Such services reply with the caller's address as the whole body, as plain
// text. The package does not trust what comes back: the body is size-limited,
// parsed strictly, and must be a public address of the family that was asked
// for. The family is forced by making the connection over IPv4 or IPv6 only,
// so a dual-stack machine can learn both of its public addresses.
package publicip

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/golestan-dev/checkip/pkg/ipscope"
)

// maxBody is the most bytes read from a reply. An address is at most 45
// characters, so anything near this size is not one.
const maxBody = 256

// Options describes one lookup.
type Options struct {
	// Endpoints are tried in order; the first valid answer wins. Only http://
	// and https:// URLs are accepted.
	Endpoints []string

	// Network is "tcp4" or "tcp6": the connection is made over that family
	// only, and the answer must be an address of that family.
	Network string

	// Timeout limits each request, including connecting. Zero means no limit
	// beyond the context.
	Timeout time.Duration

	// UserAgent is sent with each request. Empty uses Go's default.
	UserAgent string

	// Transport replaces the network layer. It exists for tests; leave it nil
	// to connect normally.
	Transport http.RoundTripper
}

// Find returns the public address reported by the first endpoint that gives a
// valid answer. If every endpoint fails, the error lists why for each one.
func Find(ctx context.Context, o Options) (netip.Addr, error) {
	if o.Network != "tcp4" && o.Network != "tcp6" {
		return netip.Addr{}, fmt.Errorf("publicip: unsupported network %q", o.Network)
	}
	if len(o.Endpoints) == 0 {
		return netip.Addr{}, errors.New("publicip: no endpoints")
	}

	client := &http.Client{Timeout: o.Timeout, Transport: o.Transport}
	if client.Transport == nil {
		client.Transport = familyTransport(o.Network)
	}

	var failures []string
	for _, ep := range o.Endpoints {
		addr, err := ask(ctx, client, ep, o)
		if err == nil {
			return addr, nil
		}
		failures = append(failures, fmt.Sprintf("%s: %v", ep, err))
		if ctx.Err() != nil {
			break // cancelled: do not keep trying the rest
		}
	}
	return netip.Addr{}, errors.New(strings.Join(failures, "; "))
}

// familyTransport returns an HTTP transport that dials only over network
// ("tcp4" or "tcp6"), whatever the URL's host resolves to. It otherwise
// behaves like http.DefaultTransport, so HTTP_PROXY and friends are honoured
// (the answer is then the proxy's address, as with curl).
func familyTransport(network string) http.RoundTripper {
	t := http.DefaultTransport.(*http.Transport).Clone()
	d := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: -1}
	t.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
		return d.DialContext(ctx, network, addr)
	}
	t.DisableKeepAlives = true // one request per connection; nothing is reused
	return t
}

// ask queries one endpoint and validates the reply.
func ask(ctx context.Context, client *http.Client, endpoint string, o Options) (netip.Addr, error) {
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		return netip.Addr{}, errors.New("not an http or https URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return netip.Addr{}, err
	}
	req.Header.Set("Accept", "text/plain")
	if o.UserAgent != "" {
		req.Header.Set("User-Agent", o.UserAgent)
	}

	resp, err := client.Do(req)
	if err != nil {
		return netip.Addr{}, unwrapURLError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return netip.Addr{}, fmt.Errorf("HTTP %s", resp.Status)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return netip.Addr{}, unwrapURLError(err)
	}
	if len(body) > maxBody {
		return netip.Addr{}, errors.New("reply is too long to be an IP address")
	}
	return parseReply(string(body), o.Network)
}

// parseReply checks a reply body: surrounding whitespace is allowed, nothing
// else; the address must be public and of the family implied by network.
func parseReply(body, network string) (netip.Addr, error) {
	text := strings.TrimSpace(body)
	if text == "" {
		return netip.Addr{}, errors.New("empty reply")
	}
	addr, err := netip.ParseAddr(text)
	if err != nil {
		return netip.Addr{}, errors.New("reply is not an IP address")
	}
	addr = addr.Unmap()
	if addr.Is4() != (network == "tcp4") {
		return netip.Addr{}, fmt.Errorf("reply %s is the wrong address family", addr)
	}
	if scope := ipscope.Of(addr); scope != "" {
		return netip.Addr{}, fmt.Errorf("reply %s is not a public address (%s)", addr, scope)
	}
	return addr, nil
}

// unwrapURLError drops the *url.Error wrapper, which repeats the method and
// URL that the caller already prints.
func unwrapURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
