// Package target turns command-line arguments and standard input into the
// list of addresses to look up.
//
// An argument is an IP literal, a hostname (resolved to every address of the
// requested family) or "-" (read more arguments from standard input).
// Problems are collected per argument instead of aborting the run, so one bad
// entry in a long list does not hide the results for the rest.
package target

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"
)

// Family restricts which IP versions are accepted.
type Family int

const (
	// The accepted IP versions. The zero value, Any, accepts both.
	Any Family = iota // IPv4 and IPv6
	V4                // IPv4 only (-4)
	V6                // IPv6 only (-6)
)

// String names the family for use in messages: "IP", "IPv4" or "IPv6".
func (f Family) String() string {
	switch f {
	case V4:
		return "IPv4"
	case V6:
		return "IPv6"
	}
	return "IP"
}

// network is the network name understood by net.Resolver.LookupNetIP.
func (f Family) network() string {
	switch f {
	case V4:
		return "ip4"
	case V6:
		return "ip6"
	}
	return "ip"
}

// Matches reports whether a is acceptable for f. IPv4-mapped IPv6 addresses
// count as IPv4, so unmap a first if it may be one.
func (f Family) Matches(a netip.Addr) bool {
	switch f {
	case V4:
		return a.Is4()
	case V6:
		return a.Is6()
	}
	return a.IsValid()
}

// Target is one address to look up.
type Target struct {
	IP netip.Addr

	// Source is the hostname the address was resolved from, exactly as the
	// user typed it. It is empty when the user gave the IP literally.
	Source string
}

// Error is a problem with a single argument.
type Error struct {
	Arg string // the offending argument; empty when not tied to one
	Err error
}

// Error formats the problem as "arg: reason", or just the reason when it
// is not tied to one argument.
func (e *Error) Error() string {
	if e.Arg == "" {
		return e.Err.Error()
	}
	return e.Arg + ": " + e.Err.Error()
}

// Unwrap returns the underlying reason, so errors.Is and errors.As work.
func (e *Error) Unwrap() error { return e.Err }

// Resolver is the part of *net.Resolver that Expand needs.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Expander expands arguments into targets.
type Expander struct {
	Resolver Resolver      // usually net.DefaultResolver
	Family   Family        // restricts both literals and resolved addresses
	Timeout  time.Duration // per hostname lookup; 0 means only ctx limits it
}

// Expand returns the targets for args, in order, plus one error per argument
// that could not be used. The two are independent: targets from the good
// arguments are returned even when errs is not empty.
//
// The argument "-" reads whitespace-separated entries from stdin, one or more
// per line, ignoring blank lines and anything after a '#'. It is read at most
// once; a repeated "-" adds nothing.
//
// IPv4-mapped IPv6 addresses (::ffff:1.2.3.4) are returned as plain IPv4.
func (e Expander) Expand(ctx context.Context, args []string, stdin io.Reader) (targets []Target, errs []error) {
	// add expands one argument and records its targets and its error, if any.
	add := func(arg string) {
		ts, err := e.one(ctx, arg)
		targets = append(targets, ts...)
		if err != nil {
			errs = append(errs, err)
		}
	}

	// stdinRead makes a repeated "-" a no-op: the stream is already used up.
	stdinRead := false
	for _, arg := range args {
		if arg != "-" {
			add(arg)
			continue
		}
		if stdinRead {
			continue
		}
		stdinRead = true
		if stdin == nil {
			errs = append(errs, &Error{Arg: "-", Err: errors.New("no standard input")})
			continue
		}
		tokens, err := readTokens(stdin)
		for _, tok := range tokens { // entries read before a failure still count
			add(tok)
		}
		if err != nil {
			errs = append(errs, &Error{Arg: "-", Err: err})
		}
	}
	return targets, errs
}

// one expands a single argument (never "-") into its targets, or returns
// an *Error saying why it cannot.
func (e Expander) one(ctx context.Context, arg string) ([]Target, error) {
	// fail builds the return values for a failed argument.
	fail := func(err error) ([]Target, error) { return nil, &Error{Arg: arg, Err: err} }

	if arg == "" {
		return fail(errors.New("empty argument"))
	}

	// An IP literal needs no lookup. Unmap it so ::ffff:1.2.3.4 is treated as
	// the IPv4 address it carries.
	if a, err := netip.ParseAddr(arg); err == nil {
		a = a.Unmap()
		if !e.Family.Matches(a) {
			return fail(fmt.Errorf("not an %s address", e.Family))
		}
		return []Target{{IP: a}}, nil
	}

	// Things that can only have been meant as an address get a precise
	// message instead of a pointless DNS query.
	if looksLikeAddr(arg) {
		return fail(errors.New("not a valid IP address"))
	}

	// Anything else is a hostname.
	addrs, err := e.lookup(ctx, e.Family.network(), arg)
	if err != nil && e.Family != Any && isNotFound(err) {
		// The host may exist but have no address of this family; ask again
		// without the restriction to tell the two cases apart.
		if _, err2 := e.lookup(ctx, "ip", arg); err2 == nil {
			return fail(fmt.Errorf("no %s address", e.Family))
		}
	}
	if err != nil {
		return fail(describeLookupError(err))
	}

	var out []Target
	// seen drops the duplicate addresses that resolvers often return.
	seen := map[netip.Addr]bool{}
	for _, a := range addrs {
		a = a.Unmap()
		if !e.Family.Matches(a) || seen[a] {
			continue
		}
		seen[a] = true
		out = append(out, Target{IP: a, Source: arg})
	}
	if len(out) == 0 {
		return fail(fmt.Errorf("no %s address", e.Family))
	}
	return out, nil
}

// lookup asks the resolver, giving up after e.Timeout when one is set.
func (e Expander) lookup(ctx context.Context, network, host string) ([]netip.Addr, error) {
	if e.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, e.Timeout)
		defer cancel()
	}
	return e.Resolver.LookupNetIP(ctx, network, host)
}

// looksLikeAddr reports whether s is shaped like an IP address that failed to
// parse: anything with a colon (hostnames have none), or dotted digits such as
// "999.1.1.1" (hostname labels cannot be all-numeric).
func looksLikeAddr(s string) bool {
	if strings.Contains(s, ":") {
		return true
	}
	if !strings.Contains(s, ".") {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; c != '.' && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// isNotFound reports whether err is a DNS "no such host" answer.
func isNotFound(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

// describeLookupError reduces a resolver error to the short reason, dropping
// the "lookup NAME on SERVER:" prefix that net.DNSError adds.
func describeLookupError(err error) error {
	var dnsErr *net.DNSError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("lookup timed out")
	case errors.Is(err, context.Canceled):
		return errors.New("lookup interrupted")
	case errors.As(err, &dnsErr):
		switch {
		case dnsErr.IsNotFound:
			return errors.New("no such host")
		case dnsErr.IsTimeout:
			return errors.New("lookup timed out")
		case dnsErr.Err != "":
			return errors.New(dnsErr.Err)
		}
	}
	return err
}

// readTokens returns the whitespace-separated entries of r, skipping blank
// lines and '#' comments.
func readTokens(r io.Reader) ([]string, error) {
	var tokens []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		tokens = append(tokens, strings.Fields(line)...)
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			err = errors.New("input line too long")
		}
		return tokens, err
	}
	return tokens, nil
}
