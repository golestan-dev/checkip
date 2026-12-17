// geodb_test.go tests opening and querying databases against the small MMDB
// files in testdata/ (made by testdata/gen).

package geodb

import (
	"bytes"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/golestan-dev/checkip/internal/config"
	"github.com/golestan-dev/checkip/internal/render"
)

// local returns a file:// database for a fixture.
func local(t *testing.T, name, file string, fields ...config.Field) config.Database {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	return config.Database{Name: name, URL: "file://" + abs, Fields: fields}
}

// The same field maps as the default config.
var (
	asnFields = []config.Field{
		{Name: "asn", Path: "autonomous_system_number"},
		{Name: "organization", Path: "autonomous_system_organization"},
	}
	countryFields = []config.Field{{Name: "country", Path: "country.iso_code"}}
)

// open opens databases or fails the test; it closes them when the test ends.
func open(t *testing.T, dbs ...config.Database) *Set {
	t.Helper()
	s, err := Open(dbs, "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// lookup runs Lookup on a literal address.
func lookup(t *testing.T, s *Set, ip string) Result {
	t.Helper()
	res, err := s.Lookup(netip.MustParseAddr(ip))
	if err != nil {
		t.Fatalf("Lookup(%s): %v", ip, err)
	}
	return res
}

// TestLookupMergesDatabases checks the normal case: fields from two
// databases, in configuration order, with their original value types.
func TestLookupMergesDatabases(t *testing.T) {
	s := open(t, local(t, "asn", "asn.mmdb", asnFields...), local(t, "country", "country.mmdb", countryFields...))

	res := lookup(t, s, "1.1.1.1")
	want := []render.Field{
		{Name: "asn", Value: uint64(13335)},
		{Name: "organization", Value: "Cloudflare, Inc."},
		{Name: "country", Value: "AU"},
	}
	if !res.Found || !reflect.DeepEqual(res.Fields, want) {
		t.Errorf("1.1.1.1 = %+v, want found with %v", res, want)
	}

	res = lookup(t, s, "2606:4700::1111")
	if !res.Found || res.Fields[0].Value != uint64(13335) || res.Fields[2].Value != "US" {
		t.Errorf("IPv6 lookup = %+v", res)
	}
}

// TestLookupIPv4Mapped checks that ::ffff:a.b.c.d finds the IPv4 record.
func TestLookupIPv4Mapped(t *testing.T) {
	s := open(t, local(t, "asn", "asn.mmdb", asnFields...))
	res := lookup(t, s, "::ffff:8.8.8.8")
	if !res.Found || res.Fields[1].Value != "Google LLC" {
		t.Errorf("mapped lookup = %+v", res)
	}
}

// TestLookupNotFound checks the shape of a miss: not found, but every
// configured field present with a nil value.
func TestLookupNotFound(t *testing.T) {
	s := open(t, local(t, "asn", "asn.mmdb", asnFields...), local(t, "country", "country.mmdb", countryFields...))
	res := lookup(t, s, "100.200.1.1")
	if res.Found {
		t.Error("Found = true for an unlisted address")
	}
	if len(res.Fields) != 3 {
		t.Fatalf("fields = %+v, want 3 nil fields", res.Fields)
	}
	for _, f := range res.Fields {
		if f.Value != nil {
			t.Errorf("field %s = %v, want nil", f.Name, f.Value)
		}
	}
}

// TestPartialRecord checks that one database knowing an address and another
// not still counts as found, with only the missing fields nil.
func TestPartialRecord(t *testing.T) {
	// 5.5.5.5 is in asn.mmdb but not in country.mmdb.
	s := open(t, local(t, "asn", "asn.mmdb", asnFields...), local(t, "country", "country.mmdb", countryFields...))
	res := lookup(t, s, "5.5.5.5")
	if !res.Found || res.Fields[0].Value != uint64(64500) || res.Fields[2].Value != nil {
		t.Errorf("partial = %+v", res)
	}
}

// TestMissingPathInRecord checks a configured path the record lacks.
func TestMissingPathInRecord(t *testing.T) {
	s := open(t, local(t, "asn", "asn.mmdb", config.Field{Name: "city", Path: "city.names.en"}, config.Field{Name: "asn", Path: "autonomous_system_number"}))
	res := lookup(t, s, "1.1.1.1")
	if !res.Found || res.Fields[0].Value != nil || res.Fields[1].Value != uint64(13335) {
		t.Errorf("= %+v", res)
	}
}

// TestWholeRecord checks the no-fields mode against the rich fixture.
func TestWholeRecord(t *testing.T) {
	s := open(t, local(t, "city", "city.mmdb"))
	res := lookup(t, s, "8.8.8.8")
	got := map[string]any{}
	var names []string
	for _, f := range res.Fields {
		got[f.Name] = f.Value
		names = append(names, f.Name)
	}
	want := map[string]any{
		"city.names.en":           "Mountain View",
		"country.geoname_id":      uint64(6252001),
		"country.iso_code":        "US",
		"location.latitude":       37.386,
		"location.longitude":      -122.0838,
		"subdivisions.0.iso_code": "CA",
		"subdivisions.1.iso_code": "X1",
		"traits.is_anycast":       true,
	}
	if !res.Found || !reflect.DeepEqual(got, want) {
		t.Errorf("fields = %v, want %v", got, want)
	}
	if !sortedStrings(names) {
		t.Errorf("flattened names are not in a stable sorted order: %v", names)
	}

	// No record: nothing to show, and not found.
	res = lookup(t, s, "1.1.1.1")
	if res.Found || len(res.Fields) != 0 {
		t.Errorf("miss = %+v, want nothing", res)
	}
}

// sortedStrings reports whether s is in ascending order.
func sortedStrings(s []string) bool {
	for i := 1; i < len(s); i++ {
		if s[i-1] > s[i] {
			return false
		}
	}
	return true
}

// TestIPv6InIPv4OnlyDatabase checks that an IPv4-only tree answers IPv6 with
// "not found" rather than an error, and still answers IPv4.
func TestIPv6InIPv4OnlyDatabase(t *testing.T) {
	s := open(t, local(t, "old", "ipv4only.mmdb", asnFields...))
	if res := lookup(t, s, "2606:4700::1111"); res.Found {
		t.Errorf("IPv6 in an IPv4 database: %+v", res)
	}
	if res := lookup(t, s, "1.1.1.1"); !res.Found {
		t.Error("IPv4 in an IPv4 database not found")
	}
	// An IPv4-mapped IPv6 address is an IPv4 address.
	if res := lookup(t, s, "::ffff:1.1.1.1"); !res.Found {
		t.Error("mapped address not found in an IPv4 database")
	}
}

// TestHostileValuesPassThrough documents that geodb returns values untouched;
// making them terminal-safe is render's job.
func TestHostileValuesPassThrough(t *testing.T) {
	s := open(t, local(t, "asn", "asn.mmdb", asnFields...))
	res := lookup(t, s, "5.5.5.5")
	org, _ := res.Fields[1].Value.(string)
	if !strings.Contains(org, "\x1b[31m") || !strings.Contains(org, "\u202e") {
		t.Errorf("organization = %q, want the raw hostile string", org)
	}
}

// TestPath checks where each kind of database is read from.
func TestPath(t *testing.T) {
	p, remote := Path(config.Database{Name: "asn", URL: "https://h/asn.mmdb"}, "/data")
	if p != "/data/asn.mmdb" || !remote {
		t.Errorf("remote = %q, %v", p, remote)
	}
	p, remote = Path(config.Database{Name: "asn", URL: "file:///srv/x.mmdb"}, "/data")
	if p != "/srv/x.mmdb" || remote {
		t.Errorf("local = %q, %v", p, remote)
	}
}

// TestOpenFromDataDir checks that a downloaded database is found by name in
// the data directory.
func TestOpenFromDataDir(t *testing.T) {
	dir := t.TempDir()
	data, err := os.ReadFile(filepath.Join("testdata", "asn.mmdb"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "asn.mmdb"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	s, err := Open([]config.Database{{Name: "asn", URL: "https://h/asn.mmdb", Fields: asnFields}}, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if res := lookup(t, s, "9.9.9.9"); res.Fields[1].Value != "Quad9" {
		t.Errorf("= %+v", res)
	}
}

// TestOpenErrors covers the ways opening can fail.
func TestOpenErrors(t *testing.T) {
	dir := t.TempDir()

	t.Run("remote missing", func(t *testing.T) {
		_, err := Open([]config.Database{{Name: "asn", URL: "https://h/a.mmdb"}}, dir)
		var me *MissingError
		if !errors.As(err, &me) || !me.Remote || me.Name != "asn" || me.Path != filepath.Join(dir, "asn.mmdb") {
			t.Fatalf("err = %v, want a remote MissingError", err)
		}
		if !strings.Contains(err.Error(), "run 'checkip update'") {
			t.Errorf("message %q should tell the user to run update", err)
		}
	})

	t.Run("local missing", func(t *testing.T) {
		_, err := Open([]config.Database{{Name: "mine", URL: "file:///nonexistent/x.mmdb"}}, dir)
		var me *MissingError
		if !errors.As(err, &me) || me.Remote {
			t.Fatalf("err = %v, want a local MissingError", err)
		}
		if strings.Contains(err.Error(), "update") || !strings.Contains(err.Error(), "/nonexistent/x.mmdb") {
			t.Errorf("message %q should name the path and not suggest update", err)
		}
	})

	t.Run("not an mmdb", func(t *testing.T) {
		bad := filepath.Join(dir, "bad.mmdb")
		if err := os.WriteFile(bad, []byte("this is not a database"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := Open([]config.Database{{Name: "bad", URL: "file://" + bad}}, dir)
		var me *MissingError
		if err == nil || errors.As(err, &me) || !strings.Contains(err.Error(), bad) {
			t.Errorf("err = %v, want a plain error naming %s", err, bad)
		}
	})

	t.Run("no data dir", func(t *testing.T) {
		_, err := Open([]config.Database{{Name: "asn", URL: "https://h/a.mmdb"}}, "")
		if err == nil || !strings.Contains(err.Error(), "no data directory") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("all problems reported", func(t *testing.T) {
		_, err := Open([]config.Database{
			{Name: "a", URL: "https://h/a.mmdb"},
			local(t, "ok", "asn.mmdb"),
			{Name: "b", URL: "https://h/b.mmdb"},
		}, dir)
		if err == nil || !strings.Contains(err.Error(), `"a"`) || !strings.Contains(err.Error(), `"b"`) {
			t.Errorf("err = %v, want both a and b", err)
		}
	})
}

// TestClose checks Close is idempotent.
func TestClose(t *testing.T) {
	s, err := Open([]config.Database{local(t, "asn", "asn.mmdb")}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Errorf("first Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
}

// TestStale checks the age warning against the fixtures' fixed build time
// (2025-01-01T00:00:00Z).
func TestStale(t *testing.T) {
	s := open(t, local(t, "asn", "asn.mmdb"), local(t, "country", "country.mmdb"))
	built := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	day := 24 * time.Hour

	if got := s.Stale(45*day, built.Add(45*day)); len(got) != 0 {
		t.Errorf("exactly at the limit is not stale: %v", got)
	}
	if got := s.Stale(45*day, built.Add(44*day)); len(got) != 0 {
		t.Errorf("44 days old with a 45 day limit: %v", got)
	}
	got := s.Stale(45*day, built.Add(46*day))
	if len(got) != 2 || got[0].Name != "asn" || got[1].Name != "country" || !got[0].Built.Equal(built) {
		t.Errorf("46 days old: %+v", got)
	}
	if got := s.Stale(0, built.Add(1000*day)); len(got) != 0 {
		t.Errorf("a limit of 0 must disable the check, got %v", got)
	}
	if got := s.Stale(45*day, built.Add(-10*day)); len(got) != 0 {
		t.Errorf("a database built in the future is not stale: %v", got)
	}
}

// TestLookupInvalidAddress checks that the zero Addr is a plain miss.
func TestLookupInvalidAddress(t *testing.T) {
	s := open(t, local(t, "asn", "asn.mmdb", asnFields...))
	res, err := s.Lookup(netip.Addr{})
	if err != nil || res.Found {
		t.Errorf("Lookup(zero) = %+v, %v; want a miss", res, err)
	}
}

// TestCorruptData checks that damage inside the data section surfaces as an
// error naming the database. The metadata marker locates the end of the data
// section; everything just before it is overwritten.
func TestCorruptData(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "asn.mmdb"))
	if err != nil {
		t.Fatal(err)
	}
	marker := []byte("\xab\xcd\xefMaxMind.com")
	end := bytes.LastIndex(data, marker)
	if end < 200 {
		t.Fatalf("marker not found (%d)", end)
	}
	for i := end - 150; i < end; i++ {
		data[i] = 0x20 // a pointer to itself; 0xFF would make the decoder allocate for seconds
	}
	path := filepath.Join(t.TempDir(), "corrupt.mmdb")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}

	s := open(t, config.Database{Name: "corrupt", URL: "file://" + path, Fields: asnFields})
	failed := 0
	for _, ip := range []string{"1.1.1.1", "8.8.8.8", "9.9.9.9", "5.5.5.5", "2606:4700::1"} {
		if _, err := s.Lookup(netip.MustParseAddr(ip)); err != nil {
			failed++
			if !strings.Contains(err.Error(), `database "corrupt"`) {
				t.Errorf("error %q does not name the database", err)
			}
		}
	}
	if failed == 0 {
		t.Error("no lookup reported the corrupt data")
	}
}

// TestValidate checks the fixtures pass, and that damaged and foreign files
// are rejected.
func TestValidate(t *testing.T) {
	built, err := Validate(filepath.Join("testdata", "asn.mmdb"))
	if err != nil || !built.Equal(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("Validate(asn) = %v, %v", built, err)
	}

	dir := t.TempDir()
	junk := filepath.Join(dir, "junk.mmdb")
	os.WriteFile(junk, []byte("<html>404</html>"), 0o644)
	if _, err := Validate(junk); err == nil {
		t.Error("an HTML page passed validation")
	}
	if _, err := Validate(filepath.Join(dir, "missing.mmdb")); err == nil {
		t.Error("a missing file passed validation")
	}

	// Damage inside the data section (see TestCorruptData) must be caught even
	// though the file opens.
	data, _ := os.ReadFile(filepath.Join("testdata", "asn.mmdb"))
	end := bytes.LastIndex(data, []byte("\xab\xcd\xefMaxMind.com"))
	for i := end - 150; i < end; i++ {
		data[i] = 0x20
	}
	bad := filepath.Join(dir, "bad.mmdb")
	os.WriteFile(bad, data, 0o644)
	if _, err := Validate(bad); err == nil {
		t.Error("a database with a damaged data section passed validation")
	}

	// A truncated file is also refused.
	short := filepath.Join(dir, "short.mmdb")
	os.WriteFile(short, data[:len(data)/2], 0o644)
	if _, err := Validate(short); err == nil {
		t.Error("a truncated database passed validation")
	}
}
