// target_test.go tests Expander with a fake resolver, so no test touches the
// network: literals, hostnames, stdin, family filtering and error reporting.

package target

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

// fakeResolver mimics net.Resolver: it honours the network argument and
// reports a not-found DNSError when nothing is left to return.
type fakeResolver struct {
	hosts         map[string][]string
	errs          map[string]error
	block         map[string]bool // wait for the context instead of answering
	ignoreNetwork bool            // return every address whatever the network
	calls         []string        // "network host", in order
}

// LookupNetIP implements Resolver. It records the call, honours the requested
// network and, like net.Resolver, answers with a not-found error when nothing
// is left to return.
func (f *fakeResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	f.calls = append(f.calls, network+" "+host)
	if f.block[host] {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err, ok := f.errs[host]; ok {
		return nil, err
	}
	var out []netip.Addr
	for _, s := range f.hosts[host] {
		a := netip.MustParseAddr(s)
		if !f.ignoreNetwork && ((network == "ip4" && !a.Is4()) || (network == "ip6" && !a.Is6())) {
			continue
		}
		out = append(out, a)
	}
	if len(out) == 0 {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return out, nil
}

// newResolver returns a fake that knows a few hosts, including one with a
// duplicate address and one that only has IPv4.
func newResolver() *fakeResolver {
	return &fakeResolver{hosts: map[string][]string{
		"cloudflare.com": {"104.16.132.229", "104.16.133.229", "2606:4700::6810:84e5", "104.16.132.229"},
		"v4only.example": {"192.0.2.10"},
		"Example.COM":    {"93.184.216.34"},
		"example.org":    {"198.51.100.7"},
	}}
}

// expand runs an Expander with a one-second lookup timeout and returns the
// targets plus the error messages as strings.
func expand(t *testing.T, r Resolver, fam Family, stdin io.Reader, args ...string) ([]Target, []string) {
	t.Helper()
	ts, errs := Expander{Resolver: r, Family: fam, Timeout: time.Second}.Expand(context.Background(), args, stdin)
	var msgs []string
	for _, err := range errs {
		msgs = append(msgs, err.Error())
	}
	return ts, msgs
}

// tgt builds the Target a test expects.
func tgt(ip, source string) Target { return Target{IP: netip.MustParseAddr(ip), Source: source} }

// check compares targets and error messages with the expected ones and
// reports each kind of mismatch.
func check(t *testing.T, gotT []Target, gotE []string, wantT []Target, wantE []string) {
	t.Helper()
	if !reflect.DeepEqual(gotT, wantT) {
		t.Errorf("targets:\n got %v\nwant %v", gotT, wantT)
	}
	if !reflect.DeepEqual(gotE, wantE) {
		t.Errorf("errors:\n got %q\nwant %q", gotE, wantE)
	}
}

// TestLiterals checks IP literals: no lookups, IPv4-mapped addresses
// unmapped, zones kept, repeats kept.
func TestLiterals(t *testing.T) {
	r := newResolver()
	ts, errs := expand(t, r, Any, nil, "1.1.1.1", "2606:4700:4700::1111", "::ffff:8.8.8.8", "fe80::1%eth0", "1.1.1.1")
	check(t, ts, errs, []Target{
		tgt("1.1.1.1", ""),
		tgt("2606:4700:4700::1111", ""),
		tgt("8.8.8.8", ""), // IPv4-mapped form is unmapped
		tgt("fe80::1%eth0", ""),
		tgt("1.1.1.1", ""), // asked twice, answered twice
	}, nil)
	if len(r.calls) != 0 {
		t.Errorf("literals must not touch the resolver, got calls %v", r.calls)
	}
}

// TestLiteralFamilyMismatch checks that a literal of the wrong family is
// reported, not silently dropped.
func TestLiteralFamilyMismatch(t *testing.T) {
	ts, errs := expand(t, newResolver(), V4, nil, "1.1.1.1", "2606:4700:4700::1111", "::ffff:8.8.8.8")
	check(t, ts, errs,
		[]Target{tgt("1.1.1.1", ""), tgt("8.8.8.8", "")},
		[]string{"2606:4700:4700::1111: not an IPv4 address"})

	ts, errs = expand(t, newResolver(), V6, nil, "1.1.1.1", "::ffff:8.8.8.8", "2606:4700:4700::1111")
	check(t, ts, errs,
		[]Target{tgt("2606:4700:4700::1111", "")},
		[]string{"1.1.1.1: not an IPv6 address", "::ffff:8.8.8.8: not an IPv6 address"})
}

// TestHostnames checks resolution for each family: the network passed to the
// resolver, result order, duplicate removal and the origin tag.
func TestHostnames(t *testing.T) {
	tests := []struct {
		fam      Family
		wantCall string
		want     []Target
	}{
		{Any, "ip cloudflare.com", []Target{
			tgt("104.16.132.229", "cloudflare.com"),
			tgt("104.16.133.229", "cloudflare.com"),
			tgt("2606:4700::6810:84e5", "cloudflare.com"), // duplicate address dropped
		}},
		{V4, "ip4 cloudflare.com", []Target{
			tgt("104.16.132.229", "cloudflare.com"),
			tgt("104.16.133.229", "cloudflare.com"),
		}},
		{V6, "ip6 cloudflare.com", []Target{tgt("2606:4700::6810:84e5", "cloudflare.com")}},
	}
	for _, tt := range tests {
		r := newResolver()
		ts, errs := expand(t, r, tt.fam, nil, "cloudflare.com")
		check(t, ts, errs, tt.want, nil)
		if want := []string{tt.wantCall}; !reflect.DeepEqual(r.calls, want) {
			t.Errorf("family %v: resolver calls = %v, want %v", tt.fam, r.calls, want)
		}
	}
}

// TestHostnameSourceKeepsUserSpelling checks that the origin tag is the
// hostname exactly as typed.
func TestHostnameSourceKeepsUserSpelling(t *testing.T) {
	ts, errs := expand(t, newResolver(), Any, nil, "Example.COM")
	check(t, ts, errs, []Target{tgt("93.184.216.34", "Example.COM")}, nil)
}

// Even a resolver that ignores the requested network cannot leak the wrong
// family into the results.
func TestHostnameFamilyFilteredDefensively(t *testing.T) {
	r := newResolver()
	r.ignoreNetwork = true
	ts, errs := expand(t, r, V6, nil, "cloudflare.com")
	check(t, ts, errs, []Target{tgt("2606:4700::6810:84e5", "cloudflare.com")}, nil)
}

// TestHostnameWithoutAddressOfFamily checks that a host with no address of
// the requested family is told apart from a host that does not exist.
func TestHostnameWithoutAddressOfFamily(t *testing.T) {
	r := newResolver()
	ts, errs := expand(t, r, V6, nil, "v4only.example")
	check(t, ts, errs, nil, []string{"v4only.example: no IPv6 address"})
	if want := []string{"ip6 v4only.example", "ip v4only.example"}; !reflect.DeepEqual(r.calls, want) {
		t.Errorf("resolver calls = %v, want %v", r.calls, want)
	}

	// A host that does not exist says so, whatever the family.
	r = newResolver()
	ts, errs = expand(t, r, V6, nil, "nonexistent.invalid")
	check(t, ts, errs, nil, []string{"nonexistent.invalid: no such host"})
	if len(r.calls) != 2 {
		t.Errorf("resolver calls = %v, want the restricted lookup and one retry", r.calls)
	}

	r = newResolver()
	_, errs = expand(t, r, Any, nil, "nonexistent.invalid")
	if want := []string{"nonexistent.invalid: no such host"}; !reflect.DeepEqual(errs, want) {
		t.Errorf("errors = %q, want %q", errs, want)
	}
	if len(r.calls) != 1 {
		t.Errorf("resolver calls = %v, want exactly one", r.calls)
	}
}

// TestMalformedAddressesSkipDNS checks that things shaped like an address
// but not valid are rejected without a DNS query.
func TestMalformedAddressesSkipDNS(t *testing.T) {
	r := newResolver()
	_, errs := expand(t, r, Any, nil, "999.1.1.1", "1.2.3", "1.1.1.01", "2606:4700::zzzz", "1:2:3")
	want := []string{
		"999.1.1.1: not a valid IP address",
		"1.2.3: not a valid IP address",
		"1.1.1.01: not a valid IP address",
		"2606:4700::zzzz: not a valid IP address",
		"1:2:3: not a valid IP address",
	}
	if !reflect.DeepEqual(errs, want) {
		t.Errorf("errors:\n got %q\nwant %q", errs, want)
	}
	if len(r.calls) != 0 {
		t.Errorf("malformed addresses reached the resolver: %v", r.calls)
	}
}

// Hostnames that merely look hexadecimal or numeric are still hostnames.
func TestHostnamesThatLookLikeAddresses(t *testing.T) {
	r := newResolver()
	_, errs := expand(t, r, Any, nil, "cafe.de", "12345", "1e100.net")
	if len(errs) != 3 {
		t.Errorf("errors = %q, want three no-such-host errors", errs)
	}
	if want := []string{"ip cafe.de", "ip 12345", "ip 1e100.net"}; !reflect.DeepEqual(r.calls, want) {
		t.Errorf("resolver calls = %v, want %v", r.calls, want)
	}
}

// TestErrorsDoNotStopOtherArguments checks that good arguments still give
// targets around bad ones, with errors in argument order.
func TestErrorsDoNotStopOtherArguments(t *testing.T) {
	ts, errs := expand(t, newResolver(), Any, nil, "1.1.1.1", "", "999.1.1.1", "example.org", "8.8.8.8")
	check(t, ts, errs,
		[]Target{tgt("1.1.1.1", ""), tgt("198.51.100.7", "example.org"), tgt("8.8.8.8", "")},
		[]string{"empty argument", "999.1.1.1: not a valid IP address"})
}

// TestNoArguments checks that nothing in gives nothing out.
func TestNoArguments(t *testing.T) {
	ts, errs := expand(t, newResolver(), Any, nil)
	check(t, ts, errs, nil, nil)
}

// TestResolverErrors checks that resolver failures are reduced to short
// reasons.
func TestResolverErrors(t *testing.T) {
	r := newResolver()
	r.errs = map[string]error{
		"boom.example":    errors.New("boom"),
		"timeout.example": &net.DNSError{Err: "i/o timeout", Name: "timeout.example", IsTimeout: true},
		"broken.example":  &net.DNSError{Err: "server misbehaving", Name: "broken.example", Server: "10.0.0.1:53"},
	}
	_, errs := expand(t, r, Any, nil, "boom.example", "timeout.example", "broken.example")
	want := []string{
		"boom.example: boom",
		"timeout.example: lookup timed out",
		"broken.example: server misbehaving",
	}
	if !reflect.DeepEqual(errs, want) {
		t.Errorf("errors:\n got %q\nwant %q", errs, want)
	}
}

// TestLookupTimeoutAndCancel checks the per-lookup timeout and the
// cancellation of the caller's context.
func TestLookupTimeoutAndCancel(t *testing.T) {
	r := newResolver()
	r.block = map[string]bool{"slow.example": true}

	start := time.Now()
	e := Expander{Resolver: r, Timeout: 20 * time.Millisecond}
	_, errs := e.Expand(context.Background(), []string{"slow.example", "1.1.1.1"}, nil)
	if time.Since(start) > 2*time.Second {
		t.Error("the per-lookup timeout did not fire")
	}
	if len(errs) != 1 || errs[0].Error() != "slow.example: lookup timed out" {
		t.Errorf("errors = %v, want a single timeout error", errs)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, errs = Expander{Resolver: r}.Expand(ctx, []string{"slow.example"}, nil)
	if len(errs) != 1 || errs[0].Error() != "slow.example: lookup interrupted" {
		t.Errorf("errors = %v, want a single interrupted error", errs)
	}
}

// TestStdin checks the stdin format: several entries per line, blank lines,
// comments and hostnames.
func TestStdin(t *testing.T) {
	in := "1.1.1.1 8.8.8.8\n# a comment\n\n   2606:4700:4700::1111   # trailing comment\nexample.org\n\t9.9.9.9"
	ts, errs := expand(t, newResolver(), Any, strings.NewReader(in), "-")
	check(t, ts, errs, []Target{
		tgt("1.1.1.1", ""),
		tgt("8.8.8.8", ""),
		tgt("2606:4700:4700::1111", ""),
		tgt("198.51.100.7", "example.org"),
		tgt("9.9.9.9", ""),
	}, nil)
}

// TestStdinOrderAndFamily checks that stdin entries expand in place, in
// argument order, and obey the family filter.
func TestStdinOrderAndFamily(t *testing.T) {
	ts, errs := expand(t, newResolver(), V4, strings.NewReader("1.1.1.1\n2606:4700:4700::1111\n"), "9.9.9.9", "-", "4.4.4.4")
	check(t, ts, errs,
		[]Target{tgt("9.9.9.9", ""), tgt("1.1.1.1", ""), tgt("4.4.4.4", "")},
		[]string{"2606:4700:4700::1111: not an IPv4 address"})
}

// TestStdinReadOnce checks that a second "-" adds nothing.
func TestStdinReadOnce(t *testing.T) {
	ts, errs := expand(t, newResolver(), Any, strings.NewReader("1.1.1.1\n"), "-", "-")
	check(t, ts, errs, []Target{tgt("1.1.1.1", "")}, nil)
}

// TestStdinErrors covers the stdin failure modes: no stdin, a bad entry, a
// read error mid-stream and an over-long line.
func TestStdinErrors(t *testing.T) {
	// "-" without stdin
	ts, errs := expand(t, newResolver(), Any, nil, "-")
	check(t, ts, errs, nil, []string{"-: no standard input"})

	// a bad entry is reported under its own text, not under "-"
	ts, errs = expand(t, newResolver(), Any, strings.NewReader("1.1.1.1\n999.1.1.1\n"), "-")
	check(t, ts, errs, []Target{tgt("1.1.1.1", "")}, []string{"999.1.1.1: not a valid IP address"})

	// a read failure keeps what was read before it
	broken := io.MultiReader(strings.NewReader("1.1.1.1\n"), iotest.ErrReader(errors.New("disk on fire")))
	ts, errs = expand(t, newResolver(), Any, broken, "-")
	check(t, ts, errs, []Target{tgt("1.1.1.1", "")}, []string{"-: disk on fire"})

	// an absurdly long line
	ts, errs = expand(t, newResolver(), Any, strings.NewReader(strings.Repeat("a", 2<<20)), "-")
	check(t, ts, errs, nil, []string{"-: input line too long"})
}

// TestErrorType checks that an error can be recovered as *Error with
// errors.As and unwrapped.
func TestErrorType(t *testing.T) {
	_, errs := Expander{Resolver: newResolver()}.Expand(context.Background(), []string{"999.1.1.1"}, nil)
	if len(errs) != 1 {
		t.Fatalf("want one error, got %v", errs)
	}
	var te *Error
	if !errors.As(errs[0], &te) || te.Arg != "999.1.1.1" {
		t.Errorf("error %v is not a *Error for the argument", errs[0])
	}
	if te.Unwrap() == nil {
		t.Error("Unwrap returned nil")
	}
}

// TestFamily checks the names and the matching rules of each Family.
func TestFamily(t *testing.T) {
	v4, v6, zero := netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("::1"), netip.Addr{}
	tests := []struct {
		f              Family
		str, net       string
		v4ok, v6ok, zr bool
	}{
		{Any, "IP", "ip", true, true, false},
		{V4, "IPv4", "ip4", true, false, false},
		{V6, "IPv6", "ip6", false, true, false},
	}
	for _, tt := range tests {
		if tt.f.String() != tt.str || tt.f.network() != tt.net {
			t.Errorf("%d: String/network = %q/%q, want %q/%q", tt.f, tt.f.String(), tt.f.network(), tt.str, tt.net)
		}
		if tt.f.Matches(v4) != tt.v4ok || tt.f.Matches(v6) != tt.v6ok || tt.f.Matches(zero) != tt.zr {
			t.Errorf("%v: Matches wrong for v4/v6/zero", tt.f)
		}
	}
}
