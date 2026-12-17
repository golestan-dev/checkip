// config_test.go tests parsing, defaults, layering and validation.

package config

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestDefault checks that the embedded default.toml parses, validates and has
// the values documented in it. It is the guard for the file's contents.
func TestDefault(t *testing.T) {
	c := Default()
	if c.Source != "" {
		t.Errorf("Source = %q, want empty for built-in defaults", c.Source)
	}
	if c.Timeout.Std() != 3*time.Second {
		t.Errorf("Timeout = %v, want 3s", c.Timeout)
	}
	if c.StaleAfter.Std() != 45*24*time.Hour {
		t.Errorf("StaleAfter = %v, want 45d", c.StaleAfter)
	}
	if !c.PublicIPLookup {
		t.Error("PublicIPLookup = false, want true")
	}
	if want := []string{"https://api.ipify.org", "https://icanhazip.com"}; !reflect.DeepEqual(c.IPEndpoints, want) {
		t.Errorf("IPEndpoints = %v, want %v", c.IPEndpoints, want)
	}
	if want := (Output{Color: "auto", Format: "pretty", Short: "{ip} {asn} {organization} {country}", Missing: "-"}); c.Output != want {
		t.Errorf("Output = %+v, want %+v", c.Output, want)
	}

	// Databases and, above all, the order of their fields as written.
	if len(c.Databases) != 2 {
		t.Fatalf("got %d databases, want 2", len(c.Databases))
	}
	asn, country := c.Databases[0], c.Databases[1]
	if asn.Name != "asn" || country.Name != "country" {
		t.Errorf("database names = %q, %q; want asn, country", asn.Name, country.Name)
	}
	wantASN := []Field{
		{"asn", "autonomous_system_number"},
		{"organization", "autonomous_system_organization"},
	}
	if !reflect.DeepEqual(asn.Fields, wantASN) {
		t.Errorf("asn fields = %v, want %v", asn.Fields, wantASN)
	}
	if want := []Field{{"country", "country.iso_code"}}; !reflect.DeepEqual(country.Fields, want) {
		t.Errorf("country fields = %v, want %v", country.Fields, want)
	}
}

// TestDefaultIsACopy checks that changing one Default() result cannot leak
// into the next, since callers apply flags on top of it.
func TestDefaultIsACopy(t *testing.T) {
	a := Default()
	a.IPEndpoints[0] = "changed"
	a.Databases[0].Name = "changed"
	a.Databases[0].Fields[0].Name = "changed"

	b := Default()
	if b.IPEndpoints[0] == "changed" || b.Databases[0].Name == "changed" || b.Databases[0].Fields[0].Name == "changed" {
		t.Error("modifying one Default() leaked into another")
	}
}

// TestFieldOrderFollowsFile guards the ordering trick in databases(): names
// that are not alphabetical must come back in file order, across tables.
func TestFieldOrderFollowsFile(t *testing.T) {
	c, err := Parse([]byte(`
[[database]]
name = "one"
url = "file:///a.mmdb"
[database.fields]
zeta = "z"
alpha = "a"
mid = "m"

[[database]]
name = "two"
url = "file:///b.mmdb"

[[database]]
name = "three"
url = "file:///c.mmdb"
[database.fields]
yy = "y"
bb = "b"
`), "t.toml")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range c.Databases {
		got = append(got, d.Name+":")
		for _, f := range d.Fields {
			got = append(got, f.Name)
		}
	}
	want := []string{"one:", "zeta", "alpha", "mid", "two:", "three:", "yy", "bb"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

// TestPartialFileKeepsDefaults checks the layering rule: keys that are absent
// keep their default, keys that are present replace it.
func TestPartialFileKeepsDefaults(t *testing.T) {
	c, err := Parse([]byte(`
timeout = "10s"
[output]
format = "json"
`), "p.toml")
	if err != nil {
		t.Fatal(err)
	}
	if c.Timeout.Std() != 10*time.Second || c.Output.Format != "json" {
		t.Errorf("file values not applied: timeout=%v format=%q", c.Timeout, c.Output.Format)
	}
	d := Default()
	if c.StaleAfter != d.StaleAfter || c.Output.Color != "auto" || c.Output.Missing != "-" || !c.PublicIPLookup {
		t.Errorf("defaults lost: %+v", c)
	}
	if !reflect.DeepEqual(c.Databases, d.Databases) || !reflect.DeepEqual(c.IPEndpoints, d.IPEndpoints) {
		t.Error("databases or endpoints changed although the file did not mention them")
	}
	if c.Source != "p.toml" {
		t.Errorf("Source = %q, want p.toml", c.Source)
	}
}

// TestExplicitZeroValuesApply checks that a file can set a key to its zero
// value (false, empty list, "0"), which must not be mistaken for "absent".
func TestExplicitZeroValuesApply(t *testing.T) {
	c, err := Parse([]byte(`
public_ip_lookup = false
ip_endpoints = []
stale_after = "0"
[output]
missing = ""
`), "z.toml")
	if err != nil {
		t.Fatal(err)
	}
	if c.PublicIPLookup {
		t.Error("public_ip_lookup = false was ignored")
	}
	if len(c.IPEndpoints) != 0 {
		t.Errorf("ip_endpoints = %v, want empty", c.IPEndpoints)
	}
	if c.StaleAfter != 0 {
		t.Errorf("stale_after = %v, want 0", c.StaleAfter)
	}
	if c.Output.Missing != "" {
		t.Errorf("missing = %q, want empty", c.Output.Missing)
	}
}

// TestDatabasesReplaceDefaults checks that defining [[database]] replaces the
// whole default list, and that fields are optional (whole-record mode).
func TestDatabasesReplaceDefaults(t *testing.T) {
	c, err := Parse([]byte(`
[output]
short = "{ip} {scope}"

[[database]]
name = "city"
url  = "file:///srv/geo/city.mmdb"
`), "r.toml")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Databases) != 1 || c.Databases[0].Name != "city" {
		t.Fatalf("databases = %+v, want only city", c.Databases)
	}
	if len(c.Databases[0].Fields) != 0 {
		t.Errorf("fields = %v, want none (whole record)", c.Databases[0].Fields)
	}
}

// TestLocalPath checks which database URLs are used in place.
func TestLocalPath(t *testing.T) {
	cases := []struct {
		url    string
		want   string
		wantOK bool
	}{
		{"file:///srv/geo/city.mmdb", "/srv/geo/city.mmdb", true},
		{"file://localhost/srv/a.mmdb", "/srv/a.mmdb", true},
		{"FILE:///x.mmdb", "/x.mmdb", true},
		{"https://example.org/a.mmdb", "", false},
		{"http://example.org/a.mmdb", "", false},
		{"%zz", "", false},
	}
	for _, tc := range cases {
		got, ok := Database{URL: tc.url}.LocalPath()
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("LocalPath(%q) = %q, %v; want %q, %v", tc.url, got, ok, tc.want, tc.wantOK)
		}
	}
}

// minimal is a valid database table that error cases append their own
// settings to.
const minimal = `
[[database]]
name = "a"
url  = "file:///a.mmdb"
[database.fields]
x = "x"
`

// TestErrors checks that each kind of bad input is rejected with a message
// naming the problem.
func TestErrors(t *testing.T) {
	cases := []struct {
		name string
		toml string
		want string // substring of the error
	}{
		// Syntax and types.
		{"syntax", "timeout = ", "t.toml:1:"},
		{"wrong type", "public_ip_lookup = \"yes\"", "incompatible types"},
		{"bad duration", `timeout = "soon"`, `invalid duration "soon"`},
		{"negative duration", `stale_after = "-1s"`, "negative duration"},
		{"duration as number", "timeout = 3", `invalid duration "3"`},

		// Unknown keys, at each level.
		{"unknown top key", "colour = true", `unknown key "colour"`},
		{"unknown output key", "[output]\ncolour = 1", `unknown key "output.colour"`},
		{"removed key", "resolve_hosts = true", `unknown key "resolve_hosts"`},
		{"unknown db key", "[[database]]\nname = \"a\"\nurl = \"file:///a\"\npath = \"/x\"", `unknown key`},

		// Numbers.
		{"zero timeout", `timeout = "0s"`, "timeout must be greater than 0"},

		// Public IP lookup.
		{"lookup without endpoints", "ip_endpoints = []", "ip_endpoints is empty"},
		{"stun scheme", `ip_endpoints = ["stun://stun.l.google.com:19302"]`, `unsupported scheme "stun"`},
		{"no scheme", `ip_endpoints = ["api.ipify.org"]`, "missing scheme"},
		{"no host", `ip_endpoints = ["https://"]`, "missing host"},
		{"endpoint not a url", `ip_endpoints = ["http://a b"]`, "not a valid URL"},

		// Output.
		{"bad color", "[output]\ncolor = \"yes\"", `output.color: unknown value "yes"`},
		{"bad format", "[output]\nformat = \"xml\"", "output.format"},
		{"bad template", "[output]\nshort = \"{ip\"", "output.short"},
		{"unknown placeholder", "[output]\nshort = \"{ip} {nope}\"", "unknown placeholder {nope}"},

		// Databases.
		{"no databases", "[[database]]\n", "name is required"},
		{"missing name", "[[database]]\nurl = \"file:///a\"", "database #1: name is required"},
		{"name has slash", "[[database]]\nname = \"../x\"\nurl = \"file:///a\"", `invalid name`},
		{"name uppercase", "[[database]]\nname = \"ASN\"\nurl = \"file:///a\"", `invalid name`},
		{"name leading dash", "[[database]]\nname = \"-a\"\nurl = \"file:///a\"", `invalid name`},
		{"name too long", "[[database]]\nname = \"" + strings.Repeat("a", 33) + "\"\nurl = \"file:///a\"", `invalid name`},
		{"duplicate name", minimal + minimal, `name is used more than once`},
		{"missing url", "[[database]]\nname = \"a\"", "missing scheme"},
		{"relative file url", "[[database]]\nname = \"a\"\nurl = \"file://rel/a.mmdb\"", "no host"},
		{"file url no path", "[[database]]\nname = \"a\"\nurl = \"file://\"", "absolute path"},
		{"ftp url", "[[database]]\nname = \"a\"\nurl = \"ftp://h/a\"", `unsupported scheme "ftp"`},
		{"http no host", "[[database]]\nname = \"a\"\nurl = \"http://\"", "missing host"},
		{"url not a url", "[[database]]\nname = \"a\"\nurl = \"http://a b\"", "not a valid URL"},

		// Fields.
		{"reserved field", "[[database]]\nname = \"a\"\nurl = \"file:///a\"\n[database.fields]\nip = \"x\"", "reserved"},
		{"scope field", "[[database]]\nname = \"a\"\nurl = \"file:///a\"\n[database.fields]\nscope = \"x\"", "reserved"},
		{"bad field name", "[[database]]\nname = \"a\"\nurl = \"file:///a\"\n[database.fields]\nBad = \"x\"", "name must be lowercase"},
		{"empty path", "[[database]]\nname = \"a\"\nurl = \"file:///a\"\n[database.fields]\nx = \"\"", "must be dotted names"},
		{"path empty segment", "[[database]]\nname = \"a\"\nurl = \"file:///a\"\n[database.fields]\nx = \"a..b\"", "must be dotted names"},
		{"field in two databases", minimal + strings.Replace(minimal, `"a"`, `"b"`, 1), `already defined by database "a"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Parse([]byte(tc.toml), "t.toml")
			if err == nil {
				t.Fatalf("Parse succeeded (%+v), want error containing %q", c, tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to contain %q", err, tc.want)
			}
			if !strings.Contains(err.Error(), "t.toml") {
				t.Errorf("error %q does not name the file", err)
			}
		})
	}
}

// TestAllProblemsReported checks that several mistakes are all listed at
// once, so a user does not fix them one run at a time.
func TestAllProblemsReported(t *testing.T) {
	_, err := Parse([]byte("timeout = \"0s\"\ncolour = 1\n[output]\ncolor = \"x\""), "m.toml")
	if err == nil {
		t.Fatal("want an error")
	}
	// Unknown keys stop validation (the file is not understood), so only that
	// one is expected here; then fix it and expect the others together.
	if !strings.Contains(err.Error(), "colour") {
		t.Errorf("error = %q", err)
	}

	_, err = Parse([]byte("timeout = \"0s\"\n[output]\ncolor = \"x\"\nformat = \"y\""), "m.toml")
	if err == nil {
		t.Fatal("want an error")
	}
	for _, want := range []string{"timeout", "output.color", "output.format"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q is missing %q", err, want)
		}
	}
	if n := strings.Count(err.Error(), "m.toml"); n != 3 {
		t.Errorf("each problem should name the file; got %d mentions in %q", n, err)
	}
}

// TestTemplateWithWholeRecordDatabase checks that placeholders are not
// rejected when some database has no field list: their names are unknown.
func TestTemplateWithWholeRecordDatabase(t *testing.T) {
	_, err := Parse([]byte(`
[output]
short = "{ip} {whatever}"
[[database]]
name = "city"
url = "file:///c.mmdb"
`), "w.toml")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// TestValidate checks that Validate catches a hand-modified Config, which is
// how flag overrides get checked.
func TestValidate(t *testing.T) {
	c := Default()
	if err := c.Validate(); err != nil {
		t.Fatalf("defaults should validate: %v", err)
	}
	c.Timeout = 0
	c.Output.Format = "nope"
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "timeout") || !strings.Contains(err.Error(), "output.format") {
		t.Errorf("Validate() = %v, want both problems", err)
	}

	// Values a file cannot produce but a flag override could.
	c = Default()
	c.StaleAfter = -1
	c.Databases = nil
	err = c.Validate()
	if err == nil || !strings.Contains(err.Error(), "stale_after") || !strings.Contains(err.Error(), "at least one [[database]]") {
		t.Errorf("Validate() = %v, want stale_after and database problems", err)
	}
}

// TestValidDatabaseName pins the file-name rules.
func TestValidDatabaseName(t *testing.T) {
	good := []string{"a", "asn", "dbip-country", "geo_2", "0day", strings.Repeat("a", 32)}
	bad := []string{"", "-a", "_a", "A", "a b", "a/b", "..", ".hidden", "a.mmdb", "é", strings.Repeat("a", 33)}
	for _, s := range good {
		if !validDatabaseName(s) {
			t.Errorf("validDatabaseName(%q) = false, want true", s)
		}
	}
	for _, s := range bad {
		if validDatabaseName(s) {
			t.Errorf("validDatabaseName(%q) = true, want false", s)
		}
	}
}
