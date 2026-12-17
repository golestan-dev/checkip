// publicip_test.go tests the lookup against local HTTP servers and a fake
// transport. Nothing here touches the internet.

package publicip

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// serve starts a server that answers every request with status and body, and
// returns its URL.
func serve(t *testing.T, status int, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// find runs Find over IPv4 against the given endpoints.
func find(endpoints ...string) (netip.Addr, error) {
	return Find(context.Background(), Options{Endpoints: endpoints, Network: "tcp4", Timeout: 2 * time.Second})
}

// TestFindSuccess covers the accepted spellings of a good answer.
func TestFindSuccess(t *testing.T) {
	for _, body := range []string{"8.8.8.8", "8.8.8.8\n", "  8.8.8.8\r\n", "\n8.8.8.8\n\n", "::ffff:8.8.8.8\n"} {
		got, err := find(serve(t, 200, body))
		if err != nil || got != netip.MustParseAddr("8.8.8.8") {
			t.Errorf("body %q: got %v, %v", body, got, err)
		}
	}
}

// TestFindRejectsBadAnswers covers every answer that must not be accepted.
func TestFindRejectsBadAnswers(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"server error", 500, "8.8.8.8", "HTTP 500"},
		{"not found", 404, "8.8.8.8", "HTTP 404"},
		{"empty", 200, "", "empty reply"},
		{"whitespace only", 200, " \n", "empty reply"},
		{"html", 200, "<html>8.8.8.8</html>", "not an IP address"},
		{"extra text", 200, "your ip is 8.8.8.8", "not an IP address"},
		{"two addresses", 200, "8.8.8.8 1.1.1.1", "not an IP address"},
		{"with port", 200, "8.8.8.8:80", "not an IP address"},
		{"cidr", 200, "8.8.8.0/24", "not an IP address"},
		{"too long", 200, strings.Repeat("1", 300), "too long"},
		{"wrong family", 200, "2606:4700::1111", "wrong address family"},
		{"private", 200, "192.168.1.1", "not a public address (private)"},
		{"loopback", 200, "127.0.0.1", "not a public address (loopback)"},
		{"unspecified", 200, "0.0.0.0", "not a public address"},
		{"documentation", 200, "203.0.113.5", "not a public address"},
	}
	for _, tc := range cases {
		_, err := find(serve(t, tc.status, tc.body))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to contain %q", tc.name, err, tc.want)
		}
	}
}

// TestFindFallsBack checks that a failing endpoint is skipped, and that the
// order is respected.
func TestFindFallsBack(t *testing.T) {
	bad := serve(t, 500, "")
	junk := serve(t, 200, "nope")
	first := serve(t, 200, "8.8.8.8")
	second := serve(t, 200, "1.1.1.1")

	got, err := find(bad, junk, first, second)
	if err != nil || got != netip.MustParseAddr("8.8.8.8") {
		t.Errorf("= %v, %v; want the first good endpoint's answer", got, err)
	}
}

// TestFindAllFail checks that the error names every endpoint.
func TestFindAllFail(t *testing.T) {
	a, b := serve(t, 500, ""), serve(t, 200, "x")
	_, err := find(a, b)
	if err == nil || !strings.Contains(err.Error(), a+": HTTP 500") || !strings.Contains(err.Error(), b+": reply is not an IP") {
		t.Errorf("err = %v, want both endpoints with their reasons", err)
	}
}

// TestFindConnectionRefused checks a dead endpoint is an error, not a hang,
// and that the error does not repeat the URL twice.
func TestFindConnectionRefused(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := find(url)
	if err == nil || strings.Count(err.Error(), url) != 1 {
		t.Errorf("err = %v, want one mention of %s", err, url)
	}
}

// TestFindTimeout checks that the per-request timeout applies and the next
// endpoint is still tried.
func TestFindTimeout(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	t.Cleanup(slow.Close)
	good := serve(t, 200, "8.8.8.8")

	start := time.Now()
	got, err := Find(context.Background(), Options{Endpoints: []string{slow.URL, good}, Network: "tcp4", Timeout: 100 * time.Millisecond})
	if err != nil || got != netip.MustParseAddr("8.8.8.8") {
		t.Errorf("= %v, %v", got, err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("took %v; the timeout was not applied", took)
	}
}

// TestFindContextCancelled checks that cancelling stops the search at once.
func TestFindContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	t.Cleanup(srv.Close)

	_, err := Find(ctx, Options{Endpoints: []string{srv.URL, srv.URL, srv.URL}, Network: "tcp4"})
	if err == nil || hits != 0 {
		t.Errorf("err = %v, hits = %d; want an error and no requests", err, hits)
	}
	if n := strings.Count(err.Error(), srv.URL); n != 1 {
		t.Errorf("the remaining endpoints were tried after cancellation: %v", err)
	}
}

// TestFindFollowsRedirect checks that a redirecting endpoint still works.
func TestFindFollowsRedirect(t *testing.T) {
	target := serve(t, 200, "8.8.8.8")
	redirect := httptest.NewServer(http.RedirectHandler(target, http.StatusFound))
	t.Cleanup(redirect.Close)
	if got, err := find(redirect.URL); err != nil || got != netip.MustParseAddr("8.8.8.8") {
		t.Errorf("= %v, %v", got, err)
	}
}

// TestFindSendsHeaders checks the request that goes out.
func TestFindSendsHeaders(t *testing.T) {
	var gotUA, gotAccept, gotMethod string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA, gotAccept, gotMethod = r.UserAgent(), r.Header.Get("Accept"), r.Method
		io.WriteString(w, "8.8.8.8")
	}))
	t.Cleanup(srv.Close)

	_, err := Find(context.Background(), Options{Endpoints: []string{srv.URL}, Network: "tcp4", UserAgent: "checkip/test"})
	if err != nil || gotUA != "checkip/test" || gotAccept != "text/plain" || gotMethod != "GET" {
		t.Errorf("err=%v ua=%q accept=%q method=%q", err, gotUA, gotAccept, gotMethod)
	}
}

// TestFindForcesFamily checks that the connection really is made over the
// requested family: the test server listens on IPv4 only, so asking over
// tcp6 must fail to connect even though the URL is an IPv4 literal.
func TestFindForcesFamily(t *testing.T) {
	url := serve(t, 200, "2606:4700::1111")
	if _, err := Find(context.Background(), Options{Endpoints: []string{url}, Network: "tcp6", Timeout: 2 * time.Second}); err == nil {
		t.Error("tcp6 reached an IPv4-only server")
	}
}

// roundTripFunc adapts a function to http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestFindIPv6 checks the IPv6 path through a fake transport.
func TestFindIPv6(t *testing.T) {
	tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Status: "200 OK", Body: io.NopCloser(strings.NewReader("2606:4700::1111\n")), Request: r}, nil
	})
	got, err := Find(context.Background(), Options{Endpoints: []string{"https://v6.example"}, Network: "tcp6", Transport: tr})
	if err != nil || got != netip.MustParseAddr("2606:4700::1111") {
		t.Errorf("= %v, %v", got, err)
	}
	// The same reply is wrong over IPv4.
	_, err = Find(context.Background(), Options{Endpoints: []string{"https://v6.example"}, Network: "tcp4", Transport: tr})
	if err == nil || !strings.Contains(err.Error(), "wrong address family") {
		t.Errorf("err = %v", err)
	}
}

// TestFindBadOptions covers invalid arguments.
func TestFindBadOptions(t *testing.T) {
	ctx := context.Background()
	if _, err := Find(ctx, Options{Endpoints: []string{"http://x"}, Network: "udp"}); err == nil {
		t.Error("want an error for a bad network")
	}
	if _, err := Find(ctx, Options{Network: "tcp4"}); err == nil {
		t.Error("want an error for no endpoints")
	}
	for _, ep := range []string{"ftp://x", "stun://x:3478", "api.ipify.org", "", "file:///etc/passwd"} {
		_, err := Find(ctx, Options{Endpoints: []string{ep}, Network: "tcp4"})
		if err == nil || !strings.Contains(err.Error(), "not an http or https URL") {
			t.Errorf("endpoint %q: err = %v", ep, err)
		}
	}
	// A malformed URL that passes the prefix check.
	if _, err := Find(ctx, Options{Endpoints: []string{"http://a b"}, Network: "tcp4"}); err == nil {
		t.Error("want an error for a malformed URL")
	}
}

// TestBodyReadError checks that a connection dropped mid-body is an error.
func TestBodyReadError(t *testing.T) {
	tr := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Status: "200 OK", Body: io.NopCloser(iotestErrReader{}), Request: r}, nil
	})
	_, err := Find(context.Background(), Options{Endpoints: []string{"http://x"}, Network: "tcp4", Transport: tr})
	if err == nil || !strings.Contains(err.Error(), "unexpected EOF") {
		t.Errorf("err = %v", err)
	}
}

// iotestErrReader fails every read.
type iotestErrReader struct{}

func (iotestErrReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
