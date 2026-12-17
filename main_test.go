// main_test.go drives run() the way a user does: with an argument list,
// capturing what the program prints and its exit code.

package main

import (
	"bytes"
	"context"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// runCapture calls run and returns its exit code with everything it wrote to
// stdout and stderr.
func runCapture(args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = run(args, &out, &errb)
	return code, out.String(), errb.String()
}

// TestVersion checks that --version and -V print the build version, exit 0
// and write nothing to stderr.
func TestVersion(t *testing.T) {
	for _, flag := range []string{"--version", "-V"} {
		code, out, errs := runCapture(flag)
		if code != 0 {
			t.Errorf("%s: exit code = %d, want 0", flag, code)
		}
		if want := "checkip " + version + "\n"; out != want {
			t.Errorf("%s: stdout = %q, want %q", flag, out, want)
		}
		if errs != "" {
			t.Errorf("%s: unexpected stderr %q", flag, errs)
		}
	}
}

// TestNoAddressYet pins the temporary behaviour of a bare `checkip`: it
// explains itself on stderr and exits 2. Delete it once local and public
// address detection land.
func TestNoAddressYet(t *testing.T) {
	useEnv(t, nil)
	code, out, errs := runCapture("--no-public-ip-lookup")
	if code != 2 || out != "" || !strings.HasPrefix(errs, "checkip: ") {
		t.Errorf("code=%d stdout=%q stderr=%q", code, out, errs)
	}
}

// TestUpdateNotImplementedYet pins the placeholder for `checkip update`.
// Delete it when update lands.
func TestUpdateNotImplementedYet(t *testing.T) {
	code, _, errs := runCapture("update")
	if code != 2 || !strings.Contains(errs, "not implemented") {
		t.Errorf("code=%d stderr=%q", code, errs)
	}
}

// TestHelp checks that -h and --help print the usage on stdout and exit 0.
func TestHelp(t *testing.T) {
	for _, flag := range []string{"-h", "--help"} {
		code, out, errs := runCapture(flag)
		if code != 0 || !strings.HasPrefix(out, "usage: checkip") || errs != "" {
			t.Errorf("%s: code=%d stderr=%q stdout starts %q", flag, code, errs, out[:min(len(out), 20)])
		}
	}
}

// TestBadFlags checks that a bad command line exits 2 with a one-line reason
// and a pointer to --help, and prints nothing on stdout.
func TestBadFlags(t *testing.T) {
	for _, args := range [][]string{{"--nope"}, {"-4", "-6"}, {"--timeout", "x"}} {
		code, out, errs := runCapture(args...)
		if code != 2 || out != "" || !strings.HasPrefix(errs, "checkip: ") || !strings.HasSuffix(errs, "try 'checkip --help'\n") {
			t.Errorf("%v: code=%d stdout=%q stderr=%q", args, code, out, errs)
		}
	}
}

// fakeDNS answers every hostname lookup from a fixed table.
type fakeDNS map[string][]netip.Addr

func (f fakeDNS) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if a, ok := f[host]; ok {
		return a, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

// TestLookupEndToEnd runs a real lookup through run(): flags, config, a
// fixture database, stdin, a fake resolver, and the exit code.
func TestLookupEndToEnd(t *testing.T) {
	useEnv(t, nil)
	oldStdin, oldResolver, oldNow := stdin, resolver, now
	t.Cleanup(func() { stdin, resolver, now = oldStdin, oldResolver, oldNow })
	stdin = strings.NewReader("9.9.9.9\n")
	resolver = fakeDNS{"dns.example": {netip.MustParseAddr("1.1.1.1")}}
	now = func() time.Time { return time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC) }

	fx, err := filepath.Abs(filepath.Join("internal", "geodb", "testdata"))
	if err != nil {
		t.Fatal(err)
	}
	code, out, errs := runCapture(
		"--db", "asn=file://"+filepath.Join(fx, "asn.mmdb"),
		"--db", "country=file://"+filepath.Join(fx, "country.mmdb"),
		"--short", "{ip} {source} {asn} {country}",
		"dns.example", "10.1.2.3", "-")
	want := "1.1.1.1 dns.example 13335 AU\n10.1.2.3 - - -\n9.9.9.9 - 19281 CH\n"
	if code != 0 || out != want || errs != "" {
		t.Errorf("code=%d\nstdout=%q\nwant   %q\nstderr=%q", code, out, want, errs)
	}
}
