// update_test.go tests `checkip update` against a local file server that
// hosts the geodb fixtures.

package app

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golestan-dev/checkip/internal/cli"
	"github.com/golestan-dev/checkip/internal/config"
)

// fixtureServer serves copies of the fixture databases (and a file that is
// not a database) with fixed modification times, and returns its URL.
func fixtureServer(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"asn.mmdb", "country.mmdb"} {
		data, err := os.ReadFile(filepath.Join(fixtures, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "junk.mmdb"), []byte("<html>not a database</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	mt := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		os.Chtimes(filepath.Join(dir, e.Name()), mt, mt)
	}
	files := http.FileServer(http.Dir(dir)) // honours If-Modified-Since
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ua := r.UserAgent(); ua != "checkip/test" {
			t.Errorf("User-Agent = %q, want checkip/test", ua)
		}
		files.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// update runs `checkip update` with the given flags and arguments.
func update(t *testing.T, tweak func(*Env), args ...string) out {
	t.Helper()
	inv, err := cli.Parse(append([]string{"update"}, args...))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var so, se bytes.Buffer
	env := Env{
		Stdout:    &so,
		Stderr:    &se,
		Locator:   config.Locator{Getenv: func(string) string { return "" }, System: "/nonexistent/checkip.toml"},
		UserAgent: "checkip/test",
		Now:       func() time.Time { return freshNow },
	}
	if tweak != nil {
		tweak(&env)
	}
	code := Update(context.Background(), inv, env)
	return out{code, so.String(), se.String()}
}

// remoteFlags points the asn and country databases at the server.
func remoteFlags(url, dataDir string) []string {
	return []string{"--data-dir", dataDir, "--db", "asn=" + url + "/asn.mmdb", "--db", "country=" + url + "/country.mmdb"}
}

// TestUpdateThenLookup is the whole story: update downloads both databases,
// a second update finds nothing to do, and lookups then work from the files.
func TestUpdateThenLookup(t *testing.T) {
	url := fixtureServer(t)
	data := t.TempDir()
	flags := remoteFlags(url, data)

	got := update(t, nil, flags...)
	if got.code != ExitOK || got.stderr != "" {
		t.Fatalf("first update: %+v", got)
	}
	for _, name := range []string{"asn", "country"} {
		want := name + ": updated ("
		if !strings.Contains(got.stdout, want) || !strings.Contains(got.stdout, "built 2025-01-01)") {
			t.Errorf("stdout %q lacks %q", got.stdout, want)
		}
	}
	if _, err := os.Stat(filepath.Join(data, "asn.mmdb")); err != nil {
		t.Error("asn.mmdb was not written")
	}
	if fi, _ := os.Stat(filepath.Join(data, "asn.mmdb")); !fi.ModTime().Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("mtime = %v, want the server's Last-Modified", fi.ModTime())
	}

	got = update(t, nil, flags...)
	if got.code != ExitOK || got.stdout != "asn: up to date\ncountry: up to date\n" || got.stderr != "" {
		t.Errorf("second update: %+v", got)
	}

	// The downloaded files serve lookups (no --db file:// involved).
	inv, _ := cli.Parse(append(flags, "--short", "{ip} {asn} {country}", "1.1.1.1"))
	var so, se bytes.Buffer
	code := Lookup(context.Background(), inv, Env{
		Stdout: &so, Stderr: &se, Now: func() time.Time { return freshNow },
		Locator: config.Locator{Getenv: func(string) string { return "" }},
	})
	if code != ExitOK || so.String() != "1.1.1.1 13335 AU\n" || se.String() != "" {
		t.Errorf("lookup after update: code=%d stdout=%q stderr=%q", code, so.String(), se.String())
	}
}

// TestUpdateNamed checks that naming databases limits the update to them.
func TestUpdateNamed(t *testing.T) {
	url := fixtureServer(t)
	data := t.TempDir()
	got := update(t, nil, append(remoteFlags(url, data), "country")...)
	if got.code != ExitOK || !strings.HasPrefix(got.stdout, "country: updated") || strings.Contains(got.stdout, "asn") {
		t.Errorf("got %+v", got)
	}
	if _, err := os.Stat(filepath.Join(data, "asn.mmdb")); err == nil {
		t.Error("asn was downloaded although only country was named")
	}
	// Naming the same database twice does it once.
	got = update(t, nil, append(remoteFlags(url, data), "country", "country")...)
	if got.stdout != "country: up to date\n" {
		t.Errorf("got %q", got.stdout)
	}
}

// TestUpdateUnknownName checks that a typo is rejected before anything runs.
func TestUpdateUnknownName(t *testing.T) {
	url := fixtureServer(t)
	data := t.TempDir()
	got := update(t, nil, append(remoteFlags(url, data), "asn", "contry", "bogus")...)
	if got.code != ExitError || got.stdout != "" ||
		!strings.Contains(got.stderr, `unknown database "contry", "bogus"`) || !strings.Contains(got.stderr, "configured: asn, country") {
		t.Errorf("got %+v", got)
	}
	if entries, _ := os.ReadDir(data); len(entries) != 0 {
		t.Error("something was downloaded before the name check")
	}
}

// TestUpdateSkipsLocalFiles checks that file:// databases are left alone and
// say so.
func TestUpdateSkipsLocalFiles(t *testing.T) {
	url := fixtureServer(t)
	data := t.TempDir()
	flags := append(remoteFlags(url, data), "--db", "mine=file://"+filepath.Join(fixtures, "city.mmdb"))
	got := update(t, nil, append(flags, "mine", "asn")...)
	if got.code != ExitOK || !strings.Contains(got.stdout, "asn: updated") || !strings.Contains(got.stdout, "mine: local file, nothing to download\n") {
		t.Errorf("got %+v", got)
	}
}

// TestUpdateFailureKeepsGoing checks that one failing database does not stop
// the others, makes the exit code 2, and leaves any existing copy in place.
func TestUpdateFailureKeepsGoing(t *testing.T) {
	url := fixtureServer(t)
	data := t.TempDir()
	flags := []string{"--data-dir", data, "--db", "asn=" + url + "/missing.mmdb", "--db", "country=" + url + "/country.mmdb"}

	// An old asn copy exists; the failed update must not remove it.
	if err := os.WriteFile(filepath.Join(data, "asn.mmdb"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := update(t, nil, flags...)
	if got.code != ExitError || !strings.Contains(got.stderr, "checkip: asn: HTTP 404") {
		t.Errorf("got %+v", got)
	}
	if !strings.HasPrefix(got.stdout, "country: updated") {
		t.Errorf("country was not updated after asn failed: %q", got.stdout)
	}
	if b, _ := os.ReadFile(filepath.Join(data, "asn.mmdb")); string(b) != "old" {
		t.Error("the old asn copy was damaged")
	}
}

// TestUpdateRejectsNonDatabase checks that a download that is not an MMDB
// never becomes the database.
func TestUpdateRejectsNonDatabase(t *testing.T) {
	url := fixtureServer(t)
	data := t.TempDir()
	got := update(t, nil, "--data-dir", data, "--db", "asn="+url+"/junk.mmdb", "--db", "country="+url+"/country.mmdb", "asn")
	if got.code != ExitError || !strings.Contains(got.stderr, "checkip: asn: downloaded file is not valid") {
		t.Errorf("got %+v", got)
	}
	if entries, _ := os.ReadDir(data); len(entries) != 0 {
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("the data directory should be empty, holds %v", names)
	}
}

// TestUpdateNoDataDir checks the error when nowhere to store files is known.
func TestUpdateNoDataDir(t *testing.T) {
	url := fixtureServer(t)
	got := update(t, nil, "--db", "asn="+url+"/asn.mmdb", "--db", "country="+url+"/country.mmdb")
	if got.code != ExitError || strings.Count(got.stderr, "no data directory") != 2 {
		t.Errorf("got %+v", got)
	}
}

// TestUpdateBadConfig checks that config errors stop the command.
func TestUpdateBadConfig(t *testing.T) {
	got := update(t, nil, "--timeout", "0s")
	if got.code != ExitError || got.stdout != "" || !strings.Contains(got.stderr, "timeout must be greater than 0") {
		t.Errorf("got %+v", got)
	}
}

// TestHumanSize pins the size format.
func TestHumanSize(t *testing.T) {
	cases := map[int64]string{
		0: "0 B", 999: "999 B", 1000: "1.0 KB", 1536: "1.5 KB", 999999: "1000.0 KB",
		1000000: "1.0 MB", 28100000: "28.1 MB", 1500000000: "1.5 GB", 2000000000000: "2.0 TB", 5000000000000000: "5000.0 TB",
	}
	for n, want := range cases {
		if got := humanSize(n); got != want {
			t.Errorf("humanSize(%d) = %q, want %q", n, got, want)
		}
	}
}
