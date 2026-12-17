// fetch_test.go tests conditional download and atomic replacement against
// local HTTP servers.

package fetch

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// modified is the Last-Modified time the test server reports.
var modified = time.Date(2026, 12, 1, 6, 30, 0, 0, time.UTC)

// server is a test file server that honours If-Modified-Since.
type server struct {
	*httptest.Server
	mu       sync.Mutex
	body     string
	lastMod  time.Time // zero: send no Last-Modified
	requests []http.Header
}

// newServer starts a server holding body, last changed at lastMod.
func newServer(t *testing.T, body string, lastMod time.Time) *server {
	t.Helper()
	s := &server{body: body, lastMod: lastMod}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.requests = append(s.requests, r.Header.Clone())
		if !s.lastMod.IsZero() {
			w.Header().Set("Last-Modified", s.lastMod.UTC().Format(http.TimeFormat))
			if ims, err := http.ParseTime(r.Header.Get("If-Modified-Since")); err == nil && !s.lastMod.After(ims) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(s.body)))
		w.Write([]byte(s.body))
	}))
	t.Cleanup(s.Close)
	return s
}

// set changes what the server serves.
func (s *server) set(body string, lastMod time.Time) {
	s.mu.Lock()
	s.body, s.lastMod = body, lastMod
	s.mu.Unlock()
}

// last returns the headers of the most recent request.
func (s *server) last() http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests[len(s.requests)-1]
}

// download runs Download with a generous timeout.
func download(t *testing.T, url, dest string, o Options) (Result, error) {
	t.Helper()
	if o.Timeout == 0 {
		o.Timeout = 5 * time.Second
	}
	return Download(context.Background(), url, dest, o)
}

// read returns a file's content or fails the test.
func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// noTemps fails if dir holds anything besides want.
func noTemps(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("directory holds %v, want %v", got, want)
	}
}

// TestFirstDownload checks a download with no local copy: unconditional
// request, right content, mtime from Last-Modified, mode 0644, no leftovers.
func TestFirstDownload(t *testing.T) {
	srv := newServer(t, "database bytes", modified)
	dir := t.TempDir()
	dest := filepath.Join(dir, "sub", "asn.mmdb") // the directory does not exist yet

	res, err := download(t, srv.URL, dest, Options{UserAgent: "checkip/test"})
	if err != nil || res.Status != Updated || res.Size != 14 || !res.LastModified.Equal(modified) {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if got := read(t, dest); got != "database bytes" {
		t.Errorf("content = %q", got)
	}
	fi, _ := os.Stat(dest)
	if !fi.ModTime().Equal(modified) || fi.Mode().Perm() != 0o644 {
		t.Errorf("mtime = %v, mode = %v; want %v, 0644", fi.ModTime(), fi.Mode().Perm(), modified)
	}
	if h := srv.last(); h.Get("If-Modified-Since") != "" || h.Get("User-Agent") != "checkip/test" {
		t.Errorf("request headers = %v", h)
	}
	noTemps(t, filepath.Dir(dest), "asn.mmdb")
}

// TestConditionalRequest checks the second run: it sends If-Modified-Since
// with the stored time, gets 304 and leaves the file alone.
func TestConditionalRequest(t *testing.T) {
	srv := newServer(t, "v1", modified)
	dest := filepath.Join(t.TempDir(), "db.mmdb")
	if _, err := download(t, srv.URL, dest, Options{}); err != nil {
		t.Fatal(err)
	}

	res, err := download(t, srv.URL, dest, Options{})
	if err != nil || res.Status != NotModified || res.Size != 0 {
		t.Fatalf("result = %+v, %v; want NotModified", res, err)
	}
	if got := srv.last().Get("If-Modified-Since"); got != modified.Format(http.TimeFormat) {
		t.Errorf("If-Modified-Since = %q, want %q", got, modified.Format(http.TimeFormat))
	}
	if read(t, dest) != "v1" {
		t.Error("file changed on 304")
	}
}

// TestNewerVersionReplaces checks that a newer server copy replaces the old.
func TestNewerVersionReplaces(t *testing.T) {
	srv := newServer(t, "v1", modified)
	dest := filepath.Join(t.TempDir(), "db.mmdb")
	if _, err := download(t, srv.URL, dest, Options{}); err != nil {
		t.Fatal(err)
	}

	later := modified.Add(24 * time.Hour)
	srv.set("version two", later)
	res, err := download(t, srv.URL, dest, Options{})
	if err != nil || res.Status != Updated || read(t, dest) != "version two" {
		t.Fatalf("result = %+v, %v, content %q", res, err, read(t, dest))
	}
	if fi, _ := os.Stat(dest); !fi.ModTime().Equal(later) {
		t.Errorf("mtime = %v, want %v", fi.ModTime(), later)
	}
}

// TestNoLastModified checks that a server without Last-Modified is always
// asked again: the file gets the epoch as its time.
func TestNoLastModified(t *testing.T) {
	srv := newServer(t, "v1", time.Time{})
	dest := filepath.Join(t.TempDir(), "db.mmdb")

	res, err := download(t, srv.URL, dest, Options{})
	if err != nil || res.Status != Updated || !res.LastModified.IsZero() {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if fi, _ := os.Stat(dest); fi.ModTime().Unix() != 0 {
		t.Errorf("mtime = %v, want the epoch", fi.ModTime())
	}

	srv.set("v2", time.Time{})
	res, err = download(t, srv.URL, dest, Options{})
	if err != nil || res.Status != Updated || read(t, dest) != "v2" {
		t.Errorf("second run = %+v, %v, %q", res, err, read(t, dest))
	}
}

// TestValidateRejects checks that an invalid download leaves the old file and
// no temporary file behind, and that Validate sees the new content.
func TestValidateRejects(t *testing.T) {
	srv := newServer(t, "garbage", modified)
	dir := t.TempDir()
	dest := filepath.Join(dir, "db.mmdb")
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.WriteFile(dest, []byte("good old data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dest, old, old); err != nil {
		t.Fatal(err)
	}

	var seen string
	_, err := download(t, srv.URL, dest, Options{Validate: func(p string) error {
		seen = read(t, p)
		return errors.New("not a database")
	}})
	if err == nil || !strings.Contains(err.Error(), "not valid") || !strings.Contains(err.Error(), "not a database") {
		t.Errorf("err = %v", err)
	}
	if seen != "garbage" {
		t.Errorf("Validate saw %q", seen)
	}
	if read(t, dest) != "good old data" {
		t.Error("the old file was replaced by an invalid download")
	}
	if fi, _ := os.Stat(dest); !fi.ModTime().Equal(old) {
		t.Error("the old file's time changed")
	}
	noTemps(t, dir, "db.mmdb")
}

// TestValidateAccepts checks the happy path with a validator.
func TestValidateAccepts(t *testing.T) {
	srv := newServer(t, "ok", modified)
	dest := filepath.Join(t.TempDir(), "db.mmdb")
	called := 0
	_, err := download(t, srv.URL, dest, Options{Validate: func(string) error { called++; return nil }})
	if err != nil || called != 1 {
		t.Errorf("err = %v, called = %d", err, called)
	}
}

// TestHTTPErrors checks that bad statuses are errors that keep the old file.
func TestHTTPErrors(t *testing.T) {
	for _, status := range []int{404, 500, 403, 301 /* without Location */} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
		}))
		dir := t.TempDir()
		dest := filepath.Join(dir, "db.mmdb")
		os.WriteFile(dest, []byte("keep"), 0o644)

		_, err := download(t, srv.URL, dest, Options{})
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), "HTTP "+strconv.Itoa(status)) {
			t.Errorf("status %d: err = %v", status, err)
		}
		if read(t, dest) != "keep" {
			t.Errorf("status %d: the file changed", status)
		}
		noTemps(t, dir, "db.mmdb")
	}
}

// TestUnexpected304 checks that a 304 with no local copy is an error rather
// than a successful no-op.
func TestUnexpected304(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotModified)
	}))
	defer srv.Close()
	dir := t.TempDir()
	if _, err := download(t, srv.URL, filepath.Join(dir, "db.mmdb"), Options{}); err == nil {
		t.Error("want an error")
	}
	noTemps(t, dir)
}

// TestTruncatedDownload checks that a connection cut short is detected and
// leaves nothing behind.
func TestTruncatedDownload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.Write([]byte("only a little"))
		// returning early with a short body makes the server drop the connection
	}))
	defer srv.Close()
	dir := t.TempDir()
	dest := filepath.Join(dir, "db.mmdb")
	os.WriteFile(dest, []byte("keep"), 0o644)

	if _, err := download(t, srv.URL, dest, Options{}); err == nil {
		t.Error("want an error for a truncated body")
	}
	if read(t, dest) != "keep" {
		t.Error("the file changed")
	}
	noTemps(t, dir, "db.mmdb")
}

// TestSizeLimit checks MaxSize, with and without a Content-Length.
func TestSizeLimit(t *testing.T) {
	srv := newServer(t, strings.Repeat("x", 100), modified)
	dir := t.TempDir()
	dest := filepath.Join(dir, "db.mmdb")
	_, err := download(t, srv.URL, dest, Options{MaxSize: 50})
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("err = %v", err)
	}
	noTemps(t, dir)

	// Exactly at the limit is fine.
	if _, err := download(t, srv.URL, dest, Options{MaxSize: 100}); err != nil {
		t.Errorf("a file of exactly MaxSize was refused: %v", err)
	}

	// A chunked reply has no Content-Length, so only the limit protects us.
	chunked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 10; i++ {
			w.Write([]byte(strings.Repeat("y", 20)))
			w.(http.Flusher).Flush()
		}
	}))
	defer chunked.Close()
	if _, err := download(t, chunked.URL, filepath.Join(dir, "c.mmdb"), Options{MaxSize: 100}); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("chunked: err = %v", err)
	}
}

// TestStalledTransfer checks that a transfer that stops sending data is
// abandoned after the timeout, however long the total would have been.
func TestStalledTransfer(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("start"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	dir := t.TempDir()
	start := time.Now()
	_, err := Download(context.Background(), srv.URL, filepath.Join(dir, "db.mmdb"), Options{Timeout: 150 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "stalled") {
		t.Errorf("err = %v, want a stall error", err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("took %v", took)
	}
	noTemps(t, dir)
}

// TestSlowButSteadyTransferIsFine checks that the timeout is not a total
// limit: a download that keeps making progress may take longer than it.
func TestSlowButSteadyTransferIsFine(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 8; i++ {
			w.Write([]byte("chunk"))
			w.(http.Flusher).Flush()
			time.Sleep(60 * time.Millisecond)
		}
	}))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "db.mmdb")
	// Total time is about 480ms; each gap is 60ms, well inside the timeout.
	if _, err := Download(context.Background(), srv.URL, dest, Options{Timeout: 200 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	if read(t, dest) != strings.Repeat("chunk", 8) {
		t.Error("content wrong")
	}
}

// TestHeaderTimeout checks that a server that never answers is given up on.
func TestHeaderTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	start := time.Now()
	_, err := Download(context.Background(), srv.URL, filepath.Join(t.TempDir(), "db.mmdb"), Options{Timeout: 100 * time.Millisecond})
	if err == nil || time.Since(start) > 3*time.Second {
		t.Errorf("err = %v after %v", err, time.Since(start))
	}
}

// TestContextCancelled checks that cancelling stops the download.
func TestContextCancelled(t *testing.T) {
	srv := newServer(t, "x", modified)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Download(ctx, srv.URL, filepath.Join(t.TempDir(), "db.mmdb"), Options{}); err == nil {
		t.Error("want an error")
	}
}

// TestRedirect checks that redirects (GitHub release downloads use one) are
// followed and the conditional header still reaches the final server.
func TestRedirect(t *testing.T) {
	final := newServer(t, "payload", modified)
	redirect := httptest.NewServer(http.RedirectHandler(final.URL, http.StatusFound))
	defer redirect.Close()
	dest := filepath.Join(t.TempDir(), "db.mmdb")

	if res, err := download(t, redirect.URL, dest, Options{}); err != nil || res.Status != Updated || read(t, dest) != "payload" {
		t.Fatalf("first: %+v, %v", res, err)
	}
	res, err := download(t, redirect.URL, dest, Options{})
	if err != nil || res.Status != NotModified {
		t.Errorf("second: %+v, %v; want NotModified through the redirect", res, err)
	}
}

// TestBadInput covers URLs that are refused and destinations that cannot be
// written.
func TestBadInput(t *testing.T) {
	for _, u := range []string{"", "ftp://h/x", "file:///etc/passwd", "stun://h:1", "h/x", "http://", "http://a b"} {
		_, err := download(t, u, filepath.Join(t.TempDir(), "x"), Options{})
		if err == nil || !strings.Contains(err.Error(), "not an http or https URL") {
			t.Errorf("URL %q: err = %v", u, err)
		}
	}

	srv := newServer(t, "x", modified)
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	os.WriteFile(blocker, nil, 0o644)
	if _, err := download(t, srv.URL, filepath.Join(blocker, "sub", "db.mmdb"), Options{}); err == nil {
		t.Error("want an error when the directory cannot be created")
	}

	// Renaming onto a directory fails; the temporary file must be cleaned up.
	target := filepath.Join(dir, "adir")
	os.Mkdir(target, 0o755)
	if _, err := download(t, srv.URL, target, Options{}); err == nil {
		t.Error("want an error when dest is a directory")
	}
	noTemps(t, dir, "adir", "file")
}

// TestConnectionRefused checks the error is plain and mentions no URL twice.
func TestConnectionRefused(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := download(t, url, filepath.Join(t.TempDir(), "db.mmdb"), Options{})
	if err == nil || strings.Contains(err.Error(), url) {
		t.Errorf("err = %v, want one without the URL", err)
	}
}

// TestInstallIncomplete checks the length check on its own: Go's HTTP client
// normally reports a short body as an error first, so this feeds install a
// reader that ends early without one.
func TestInstallIncomplete(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "db.mmdb")
	_, err := install(strings.NewReader("short"), 100, dest, modified, 1000, nil)
	if err == nil || !strings.Contains(err.Error(), "incomplete: got 5 of 100") {
		t.Errorf("err = %v", err)
	}
	noTemps(t, dir)

	// A reader that fails part way leaves nothing behind either.
	_, err = install(io.MultiReader(strings.NewReader("abc"), errReader{}), -1, dest, modified, 1000, nil)
	if err == nil {
		t.Error("want the read error")
	}
	noTemps(t, dir)
}

// errReader fails every read.
type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }
