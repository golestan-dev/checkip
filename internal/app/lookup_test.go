// lookup_test.go runs the whole lookup path against the geodb fixtures with a
// fake resolver, checking exact output, stderr and exit codes.

package app

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golestan-dev/checkip/internal/cli"
	"github.com/golestan-dev/checkip/internal/config"
	"github.com/golestan-dev/checkip/pkg/publicip"
)

// fixtures is the directory with the .mmdb test databases. Their build time
// is 2025-01-01.
var fixtures = func() string {
	p, err := filepath.Abs(filepath.Join("..", "geodb", "testdata"))
	if err != nil {
		panic(err)
	}
	return p
}()

// freshNow is a moment shortly after the fixtures were built.
var freshNow = time.Date(2025, 1, 10, 0, 0, 0, 0, time.UTC)

// fakeResolver answers hostname lookups from a map.
type fakeResolver map[string][]string

func (f fakeResolver) LookupNetIP(_ context.Context, network, host string) ([]netip.Addr, error) {
	addrs, ok := f[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	var out []netip.Addr
	for _, s := range addrs {
		a := netip.MustParseAddr(s)
		if network == "ip4" && !a.Is4() || network == "ip6" && !a.Is6() {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

// dbFlags points the ASN and country databases at the fixtures.
func dbFlags() []string {
	return []string{
		"--db", "asn=file://" + filepath.Join(fixtures, "asn.mmdb"),
		"--db", "country=file://" + filepath.Join(fixtures, "country.mmdb"),
	}
}

// out is what a run produced.
type out struct {
	code           int
	stdout, stderr string
}

// run parses args (after the fixture flags and --no-public-ip-lookup) and
// runs Lookup. Use runPublic for tests that want the public lookup on.
func run(t *testing.T, stdin string, tweak func(*Env), args ...string) out {
	t.Helper()
	return runPublic(t, stdin, tweak, append([]string{"--no-public-ip-lookup"}, args...)...)
}

// runPublic is run without --no-public-ip-lookup. Env.Public fails the test
// unless the tweak provides one, so a stray network call cannot go unnoticed.
func runPublic(t *testing.T, stdin string, tweak func(*Env), args ...string) out {
	t.Helper()
	inv, err := cli.Parse(append(dbFlags(), args...))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var so, se bytes.Buffer
	env := Env{
		Stdin:    strings.NewReader(stdin),
		Stdout:   &so,
		Stderr:   &se,
		Locator:  config.Locator{Getenv: func(string) string { return "" }, System: "/nonexistent/checkip.toml"},
		Resolver: fakeResolver{"example.org": {"8.8.8.8", "2606:4700::1111"}, "cf.example": {"1.1.1.1"}},
		Now:      func() time.Time { return freshNow },
		Public: func(context.Context, publicip.Options) (netip.Addr, error) {
			t.Error("unexpected public IP lookup")
			return netip.Addr{}, errors.New("unexpected")
		},
	}
	if tweak != nil {
		tweak(&env)
	}
	code := Lookup(context.Background(), inv, env)
	return out{code, so.String(), se.String()}
}

// check compares one run with the expected code, stdout and stderr.
func check(t *testing.T, got out, code int, stdout, stderr string) {
	t.Helper()
	if got.code != code || got.stdout != stdout || got.stderr != stderr {
		t.Errorf("got code %d\nstdout:\n%s\nstderr:\n%s\nwant code %d\nstdout:\n%s\nstderr:\n%s",
			got.code, got.stdout, got.stderr, code, stdout, stderr)
	}
}

// TestFoundGlobal is the plain success case.
func TestFoundGlobal(t *testing.T) {
	check(t, run(t, "", nil, "1.1.1.1"), ExitOK,
		"ip            1.1.1.1\n"+
			"asn           13335\n"+
			"organization  Cloudflare, Inc.\n"+
			"country       AU\n", "")
}

// TestNonGlobalIsNotLookedUp checks that private addresses show their scope,
// carry no database fields, and do not cause a failing exit code.
func TestNonGlobalIsNotLookedUp(t *testing.T) {
	check(t, run(t, "", nil, "192.168.1.1", "::1", "100.64.0.1"), ExitOK,
		"ip     192.168.1.1\n"+
			"scope  private\n\n"+
			"ip     ::1\n"+
			"scope  loopback\n\n"+
			"ip     100.64.0.1\n"+
			"scope  shared (CGNAT)\n", "")
}

// TestGlobalNotFound checks exit code 1 and the missing marker.
func TestGlobalNotFound(t *testing.T) {
	check(t, run(t, "", nil, "100.200.1.1"), ExitNoRecord,
		"ip            100.200.1.1\n"+
			"asn           -\n"+
			"organization  -\n"+
			"country       -\n", "")
}

// TestPartialRecordIsFound checks that a record in only one database is still
// a hit (exit 0).
func TestPartialRecordIsFound(t *testing.T) {
	got := run(t, "", nil, "5.5.5.5")
	if got.code != ExitOK || !strings.Contains(got.stdout, "country       -\n") {
		t.Errorf("got %+v", got)
	}
}

// TestMixed checks that one miss among hits gives exit code 1 and that the
// other addresses are still printed.
func TestMixed(t *testing.T) {
	got := run(t, "", nil, "-j", "1.1.1.1", "100.200.1.1", "10.0.0.1")
	want := `{"ip":"1.1.1.1","asn":13335,"organization":"Cloudflare, Inc.","country":"AU"}` + "\n" +
		`{"ip":"100.200.1.1","asn":null,"organization":null,"country":null}` + "\n" +
		`{"ip":"10.0.0.1","scope":"private"}` + "\n"
	check(t, got, ExitNoRecord, want, "")
}

// TestShortFormat checks --short, including a non-global address where every
// database placeholder shows the missing marker.
func TestShortFormat(t *testing.T) {
	check(t, run(t, "", nil, "--short", "{ip} {asn} {country} {scope}", "9.9.9.9", "10.0.0.1"), ExitOK,
		"9.9.9.9 19281 CH -\n10.0.0.1 - - private\n", "")
}

// TestHostnames checks resolution, the origin tag, and family filtering.
func TestHostnames(t *testing.T) {
	got := run(t, "", nil, "--short", "{ip} [{source}]", "example.org")
	check(t, got, ExitOK, "8.8.8.8 [example.org]\n2606:4700::1111 [example.org]\n", "")

	got = run(t, "", nil, "-4", "--short", "{ip} [{source}]", "example.org", "1.1.1.1")
	check(t, got, ExitOK, "8.8.8.8 [example.org]\n1.1.1.1 [-]\n", "")

	pretty := run(t, "", nil, "-6", "cf.example")
	if pretty.code != ExitError || pretty.stdout != "" || !strings.Contains(pretty.stderr, "cf.example") {
		t.Errorf("a host with no address in the family: %+v", pretty)
	}
}

// TestArgumentErrorsKeepGoing checks that a bad argument is reported, the good
// ones are still printed, and the exit code is 2 even if another address was
// also not found.
func TestArgumentErrorsKeepGoing(t *testing.T) {
	got := run(t, "", nil, "--short", "{ip}", "nosuch.invalid", "8.8.8.8", "300.1.1.1", "100.200.1.1")
	if got.code != ExitError {
		t.Errorf("code = %d, want %d", got.code, ExitError)
	}
	if got.stdout != "8.8.8.8\n100.200.1.1\n" {
		t.Errorf("stdout = %q", got.stdout)
	}
	if !strings.Contains(got.stderr, "checkip: nosuch.invalid: ") || !strings.Contains(got.stderr, "checkip: 300.1.1.1: ") {
		t.Errorf("stderr = %q", got.stderr)
	}
}

// TestStdin checks that "-" reads addresses from standard input.
func TestStdin(t *testing.T) {
	got := run(t, "# comment\n1.1.1.1 8.8.8.8\n\n9.9.9.9 # trailing\n", nil, "--short", "{ip} {country}", "-")
	check(t, got, ExitOK, "1.1.1.1 AU\n8.8.8.8 US\n9.9.9.9 CH\n", "")
}

// localConn is a connection that only reports a local address.
type localConn struct {
	net.Conn
	addr net.Addr
}

func (c localConn) LocalAddr() net.Addr { return c.addr }
func (c localConn) Close() error        { return nil }

// fakeDial reports a local address per network ("udp4", "udp6"); a network
// that is not in the map has no route.
func fakeDial(addrs map[string]string) func(string, string) (net.Conn, error) {
	return func(network, _ string) (net.Conn, error) {
		ip, ok := addrs[network]
		if !ok {
			return nil, &net.OpError{Op: "dial", Net: network, Err: errors.New("network is unreachable")}
		}
		return localConn{addr: &net.UDPAddr{IP: net.ParseIP(ip), Port: 50000}}, nil
	}
}

// withDial sets the local-address dialer for one run.
func withDial(addrs map[string]string) func(*Env) {
	return func(e *Env) { e.Dial = fakeDial(addrs) }
}

// TestOwnAddresses checks the no-argument mode: both families, each tagged
// "local", private ones shown with their scope and not looked up.
func TestOwnAddresses(t *testing.T) {
	dial := withDial(map[string]string{"udp4": "192.168.1.23", "udp6": "fd00::5"})
	check(t, run(t, "", dial), ExitOK,
		"ip     192.168.1.23 (local)\n"+
			"scope  private\n\n"+
			"ip     fd00::5 (local)\n"+
			"scope  private (ULA)\n", "")

	check(t, run(t, "", dial, "-4", "--short", "{ip} {source}"), ExitOK, "192.168.1.23 local\n", "")
	check(t, run(t, "", dial, "-6", "--short", "{ip} {source}"), ExitOK, "fd00::5 local\n", "")
}

// TestOwnAddressWithoutIPv6 checks that a missing IPv6 route is not an error
// when IPv4 works, but is one when IPv6 was asked for.
func TestOwnAddressWithoutIPv6(t *testing.T) {
	dial := withDial(map[string]string{"udp4": "10.1.1.1"})
	check(t, run(t, "", dial, "--short", "{ip}"), ExitOK, "10.1.1.1\n", "")

	got := run(t, "", dial, "-6")
	if got.code != ExitError || got.stdout != "" || !strings.Contains(got.stderr, "local v6 address") ||
		!strings.Contains(got.stderr, "unreachable") {
		t.Errorf("-6 without IPv6: %+v", got)
	}
}

// TestOwnAddressNoRoute checks that having no route at all is an error that
// names both families.
func TestOwnAddressNoRoute(t *testing.T) {
	got := run(t, "", withDial(nil))
	if got.code != ExitError || got.stdout != "" ||
		!strings.Contains(got.stderr, "local v4 address") || !strings.Contains(got.stderr, "local v6 address") {
		t.Errorf("got %+v", got)
	}
}

// TestGlobalOwnAddressIsLookedUp checks that a local address that happens to
// be public (a server with a public IP on its interface) gets database fields.
func TestGlobalOwnAddressIsLookedUp(t *testing.T) {
	got := run(t, "", withDial(map[string]string{"udp4": "8.8.8.8"}), "-4")
	check(t, got, ExitOK,
		"ip            8.8.8.8 (local)\n"+
			"asn           15169\n"+
			"organization  Google LLC\n"+
			"country       US\n", "")
}

// TestOwnAddressDefaultDialer checks that a nil Dial falls back to the real
// one instead of crashing. The result depends on the machine, so only the
// absence of a panic and a sane exit code are checked.
func TestOwnAddressDefaultDialer(t *testing.T) {
	got := run(t, "", func(e *Env) { e.Dial = nil })
	if got.code != ExitOK && got.code != ExitNoRecord && got.code != ExitError {
		t.Errorf("code = %d", got.code)
	}
}

// TestHostileValuesAreCleaned checks that the escape sequence and bidi
// override in a database value never reach the output, in any format.
func TestHostileValuesAreCleaned(t *testing.T) {
	for _, args := range [][]string{{"5.5.5.5"}, {"--short", "{organization}", "5.5.5.5"}} {
		got := run(t, "", nil, args...)
		if strings.ContainsAny(got.stdout, "\x1b\u202e") {
			t.Errorf("%v: control characters leaked: %q", args, got.stdout)
		}
		if !strings.Contains(got.stdout, "Evil?[31m Corp ?gnp.exe") {
			t.Errorf("%v: sanitised text missing: %q", args, got.stdout)
		}
	}
	// JSON escapes control characters on its own.
	got := run(t, "", nil, "-j", "5.5.5.5")
	if strings.ContainsAny(got.stdout, "\x1b\u202e") {
		t.Errorf("JSON leaked raw control characters: %q", got.stdout)
	}
}

// TestColor checks the color setting reaches the renderer: auto follows the
// terminal and NO_COLOR, always and never do not.
func TestColor(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		tty   bool
		nocol bool
		want  bool
	}{
		{"auto, pipe", nil, false, false, false},
		{"auto, tty", nil, true, false, true},
		{"auto, tty, NO_COLOR", nil, true, true, false},
		{"always, pipe", []string{"--color", "always"}, false, false, true},
		{"never, tty", []string{"--color", "never"}, true, false, false},
	}
	for _, tc := range cases {
		args := append(tc.args, "1.1.1.1")
		got := run(t, "", func(e *Env) { e.IsTTY, e.NoColor = tc.tty, tc.nocol }, args...)
		if has := strings.Contains(got.stdout, "\x1b["); has != tc.want {
			t.Errorf("%s: color = %v, want %v (output %q)", tc.name, has, tc.want, got.stdout)
		}
	}
}

// TestStaleWarning checks the warning text, that it does not change the exit
// code or stdout, and that the update hint appears only for downloaded files.
func TestStaleWarning(t *testing.T) {
	late := func(e *Env) { e.Now = func() time.Time { return time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC) } }

	got := run(t, "", late, "1.1.1.1")
	if got.code != ExitOK || !strings.Contains(got.stdout, "Cloudflare") {
		t.Errorf("a stale database must still be used: %+v", got)
	}
	want := `checkip: warning: database "asn" is 59 days old (built 2025-01-01)` + "\n" +
		`checkip: warning: database "country" is 59 days old (built 2025-01-01)` + "\n"
	if got.stderr != want {
		t.Errorf("stderr = %q, want %q", got.stderr, want)
	}

	if got := run(t, "", late, "--stale-after", "0", "1.1.1.1"); got.stderr != "" {
		t.Errorf("--stale-after 0 should silence the warning: %q", got.stderr)
	}
	if got := run(t, "", late, "--stale-after", "90d", "1.1.1.1"); got.stderr != "" {
		t.Errorf("59 days is within 90d: %q", got.stderr)
	}

	// A downloaded database (found in the data dir) gets the hint.
	dir := t.TempDir()
	data, err := os.ReadFile(filepath.Join(fixtures, "asn.mmdb"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dl.mmdb"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	got = run(t, "", late, "--data-dir", dir, "--db", "dl=https://example.org/dl.mmdb", "1.1.1.1")
	if !strings.Contains(got.stderr, `database "dl" is 59 days old (built 2025-01-01); run 'checkip update'`) {
		t.Errorf("stderr = %q, want the update hint for dl", got.stderr)
	}
	if strings.Contains(got.stderr, `"asn" is 59 days old (built 2025-01-01); run`) {
		t.Errorf("file:// databases must not suggest update: %q", got.stderr)
	}
}

// TestMissingDatabase checks that a missing downloaded database stops the run
// before any output, with the hint and exit code 2.
func TestMissingDatabase(t *testing.T) {
	got := run(t, "", nil, "--data-dir", t.TempDir(), "--db", "extra=https://example.org/x.mmdb", "1.1.1.1")
	if got.code != ExitError || got.stdout != "" || !strings.Contains(got.stderr, `database "extra" is not downloaded yet (run 'checkip update')`) {
		t.Errorf("got %+v", got)
	}

	got = run(t, "", nil, "--db", "mine=file:///nonexistent/x.mmdb", "1.1.1.1")
	if got.code != ExitError || got.stdout != "" || !strings.Contains(got.stderr, "/nonexistent/x.mmdb") {
		t.Errorf("got %+v", got)
	}
}

// TestBadConfig checks that a config problem is reported before anything runs.
func TestBadConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.toml")
	if err := os.WriteFile(path, []byte("bogus = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := run(t, "", nil, "-c", path, "1.1.1.1")
	if got.code != ExitError || got.stdout != "" || !strings.Contains(got.stderr, "unknown key") {
		t.Errorf("got %+v", got)
	}
	got = run(t, "", nil, "--color", "sometimes", "1.1.1.1")
	if got.code != ExitError || got.stdout != "" || !strings.Contains(got.stderr, "output.color") {
		t.Errorf("got %+v", got)
	}
}

// TestConfigFileIsUsed checks that databases come from a config file when no
// --db flag overrides them, via a file:// URL and a custom field name.
func TestConfigFileIsUsed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.toml")
	cfg := `
[output]
short = "{ip} {as}"
[[database]]
name = "asn"
url = "file://` + filepath.Join(fixtures, "asn.mmdb") + `"
[database.fields]
as = "autonomous_system_number"
`
	if err := os.WriteFile(path, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	inv, err := cli.Parse([]string{"-c", path, "--format", "short", "8.8.8.8"})
	if err != nil {
		t.Fatal(err)
	}
	var so, se bytes.Buffer
	code := Lookup(context.Background(), inv, Env{
		Stdout: &so, Stderr: &se, Now: func() time.Time { return freshNow },
		Locator: config.Locator{Getenv: func(string) string { return "" }},
	})
	if code != ExitOK || so.String() != "8.8.8.8 15169\n" || se.String() != "" {
		t.Errorf("code=%d stdout=%q stderr=%q", code, so.String(), se.String())
	}
}

// failWriter is a stdout that always fails, like a closed pipe.
type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, os.ErrClosed }

// TestStdoutFailure checks that a failed write is reported with exit code 2.
func TestStdoutFailure(t *testing.T) {
	got := run(t, "", func(e *Env) { e.Stdout = failWriter{} }, "1.1.1.1")
	if got.code != ExitError || !strings.HasPrefix(got.stderr, "checkip: ") {
		t.Errorf("got %+v", got)
	}
}

// TestCorruptDatabase checks that a lookup failure is reported against the
// address, the other addresses still get answers, and the exit code is 2.
func TestCorruptDatabase(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(fixtures, "asn.mmdb"))
	if err != nil {
		t.Fatal(err)
	}
	// Overwrite the end of the data section (just before the metadata marker)
	// with a self-referencing pointer byte; see geodb's TestCorruptData.
	end := bytes.LastIndex(data, []byte("\xab\xcd\xefMaxMind.com"))
	for i := end - 150; i < end; i++ {
		data[i] = 0x20
	}
	path := filepath.Join(t.TempDir(), "bad.mmdb")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}

	got := run(t, "", nil, "--db", "asn=file://"+path, "--short", "{ip}",
		"1.1.1.1", "8.8.8.8", "9.9.9.9", "5.5.5.5", "10.0.0.1")
	if got.code != ExitError || !strings.Contains(got.stderr, `database "asn"`) {
		t.Errorf("got %+v", got)
	}
	if !strings.Contains(got.stdout, "10.0.0.1\n") {
		t.Errorf("addresses that need no lookup should still print: %q", got.stdout)
	}
}

// hangingResolver never answers; it returns only when its context ends.
type hangingResolver struct{}

func (hangingResolver) LookupNetIP(ctx context.Context, _, _ string) ([]netip.Addr, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestTimeoutReachesResolver checks that the configured timeout bounds a
// hostname lookup, and that other addresses still print.
func TestTimeoutReachesResolver(t *testing.T) {
	start := time.Now()
	got := run(t, "", func(e *Env) { e.Resolver = hangingResolver{} },
		"--timeout", "50ms", "--short", "{ip}", "slow.example", "8.8.8.8")
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v: the timeout was not applied", took)
	}
	if got.code != ExitError || got.stdout != "8.8.8.8\n" || !strings.Contains(got.stderr, "slow.example") {
		t.Errorf("got %+v", got)
	}
}

// TestMissingMarker checks that --missing replaces the default marker.
func TestMissingMarker(t *testing.T) {
	got := run(t, "", nil, "--missing", "n/a", "--short", "{asn} {scope}", "100.200.1.1")
	check(t, got, ExitNoRecord, "n/a n/a\n", "")
}

// publicStub answers public lookups from a map keyed by network ("tcp4",
// "tcp6"); a missing key fails. It records every call.
type publicStub struct {
	answers map[string]string
	mu      sync.Mutex // lookups for the two families run concurrently
	calls   []publicip.Options
}

func (p *publicStub) find(_ context.Context, o publicip.Options) (netip.Addr, error) {
	p.mu.Lock()
	p.calls = append(p.calls, o)
	p.mu.Unlock()
	a, ok := p.answers[o.Network]
	if !ok {
		return netip.Addr{}, errors.New("all endpoints failed")
	}
	return netip.MustParseAddr(a), nil
}

// withPublic installs a stub and the local dialer for a runPublic call.
// stub.calls may be read once the run has returned.
func withPublic(local map[string]string, stub *publicStub) func(*Env) {
	return func(e *Env) {
		e.Dial = fakeDial(local)
		e.Public = stub.find
		e.UserAgent = "checkip/test"
	}
}

// TestOwnAndPublic checks the full bare-checkip output: local block, then
// public block, each tagged, public addresses looked up in the databases.
func TestOwnAndPublic(t *testing.T) {
	stub := &publicStub{answers: map[string]string{"tcp4": "1.1.1.1", "tcp6": "2606:4700::1111"}}
	got := runPublic(t, "", withPublic(map[string]string{"udp4": "192.168.1.23", "udp6": "fd00::5"}, stub),
		"--short", "{ip} {source} {scope} {asn}")
	check(t, got, ExitOK,
		"192.168.1.23 local private -\n"+
			"fd00::5 local private (ULA) -\n"+
			"1.1.1.1 public - 13335\n"+
			"2606:4700::1111 public - 13335\n", "")
}

// TestPublicOptions checks what the lookup is given.
func TestPublicOptions(t *testing.T) {
	stub := &publicStub{answers: map[string]string{"tcp4": "1.1.1.1"}}
	runPublic(t, "", withPublic(map[string]string{"udp4": "10.0.0.2"}, stub),
		"--ip-endpoint", "https://a.example/ip", "--ip-endpoint", "http://b.example/ip", "--timeout", "7s")
	if len(stub.calls) != 1 {
		t.Fatalf("calls = %d, want 1 (no IPv6 route, so no IPv6 lookup)", len(stub.calls))
	}
	c := stub.calls[0]
	if c.Network != "tcp4" || c.Timeout != 7*time.Second || c.UserAgent != "checkip/test" ||
		len(c.Endpoints) != 2 || c.Endpoints[0] != "https://a.example/ip" || c.Endpoints[1] != "http://b.example/ip" {
		t.Errorf("options = %+v", c)
	}
}

// TestPublicDisabled checks that --no-public-ip-lookup and the config key
// both stop the request from being made.
func TestPublicDisabled(t *testing.T) {
	stub := &publicStub{answers: map[string]string{"tcp4": "1.1.1.1"}}
	local := map[string]string{"udp4": "10.0.0.2"}
	for _, args := range [][]string{{"--no-public-ip-lookup"}, {"--public-ip-lookup=false"}} {
		got := runPublic(t, "", withPublic(local, stub), append(args, "--short", "{ip}")...)
		check(t, got, ExitOK, "10.0.0.2\n", "")
	}
	if len(stub.calls) != 0 {
		t.Errorf("lookup was made %d times although disabled", len(stub.calls))
	}

	path := filepath.Join(t.TempDir(), "c.toml")
	if err := os.WriteFile(path, []byte("public_ip_lookup = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := runPublic(t, "", withPublic(local, stub), "-c", path, "--short", "{ip}")
	check(t, got, ExitOK, "10.0.0.2\n", "")
	if len(stub.calls) != 0 {
		t.Error("lookup was made although the config disables it")
	}

	// Arguments never trigger a public lookup.
	runPublic(t, "", withPublic(local, stub), "8.8.8.8")
	if len(stub.calls) != 0 {
		t.Error("an explicit address caused a public lookup")
	}
}

// TestPublicFamilyFilter checks -4 and -6.
func TestPublicFamilyFilter(t *testing.T) {
	local := map[string]string{"udp4": "192.168.1.2", "udp6": "fd00::2"}
	for flag, want := range map[string]string{"-4": "192.168.1.2\n1.1.1.1\n", "-6": "fd00::2\n2606:4700::1111\n"} {
		stub := &publicStub{answers: map[string]string{"tcp4": "1.1.1.1", "tcp6": "2606:4700::1111"}}
		got := runPublic(t, "", withPublic(local, stub), flag, "--short", "{ip}")
		check(t, got, ExitOK, want, "")
		if len(stub.calls) != 1 {
			t.Errorf("%s: %d lookups, want 1", flag, len(stub.calls))
		}
	}
}

// TestPublicFailure checks that a failed lookup keeps the local block, is
// reported, and makes the exit code 2.
func TestPublicFailure(t *testing.T) {
	stub := &publicStub{answers: map[string]string{}} // every lookup fails
	got := runPublic(t, "", withPublic(map[string]string{"udp4": "192.168.1.2"}, stub), "--short", "{ip} {source}")
	check(t, got, ExitError, "192.168.1.2 local\n", "checkip: public v4 address: all endpoints failed\n")

	// One family works, the other (which has a route) fails.
	stub = &publicStub{answers: map[string]string{"tcp4": "1.1.1.1"}}
	got = runPublic(t, "", withPublic(map[string]string{"udp4": "192.168.1.2", "udp6": "fd00::2"}, stub), "--short", "{ip} {source}")
	check(t, got, ExitError, "192.168.1.2 local\nfd00::2 local\n1.1.1.1 public\n", "checkip: public v6 address: all endpoints failed\n")
}

// TestPublicNotFoundInDatabases checks that a public address with no record
// gives exit code 1 like any other.
func TestPublicNotFoundInDatabases(t *testing.T) {
	stub := &publicStub{answers: map[string]string{"tcp4": "100.200.1.1"}}
	got := runPublic(t, "", withPublic(map[string]string{"udp4": "10.0.0.2"}, stub), "--short", "{ip} {asn}")
	check(t, got, ExitNoRecord, "10.0.0.2 -\n100.200.1.1 -\n", "")
}

// TestNoRouteSkipsPublic checks that without any local address the public
// lookup is not even attempted.
func TestNoRouteSkipsPublic(t *testing.T) {
	stub := &publicStub{answers: map[string]string{"tcp4": "1.1.1.1"}}
	got := runPublic(t, "", withPublic(nil, stub))
	if got.code != ExitError || len(stub.calls) != 0 {
		t.Errorf("code=%d calls=%d", got.code, len(stub.calls))
	}
}
