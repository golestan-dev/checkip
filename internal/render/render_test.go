// render_test.go tests Write in all three formats, plus the helpers around it
// (ParseFormat, ResolveColor and the name rules).

package render

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"strings"
	"testing"
)

// ip parses a literal address for use in test records.
func ip(s string) netip.Addr { return netip.MustParseAddr(s) }

// ansiRE matches ANSI styling sequences, so colored output can be compared
// with plain output.
var ansiRE = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// comcast is a realistic organization name, with a comma and spaces in it.
const comcast = "Comcast Cable Communications, LLC"

// asnFields builds the three database fields used throughout these tests.
func asnFields(asn, org, cc any) []Field {
	return []Field{{"asn", asn}, {"organization", org}, {"country", cc}}
}

// write renders recs and fails the test if rendering fails.
func write(t *testing.T, recs []Record, o Options) string {
	t.Helper()
	var b bytes.Buffer
	if err := Write(&b, recs, o); err != nil {
		t.Fatalf("Write: %v", err)
	}
	return b.String()
}

// The dual-stack example from the design: local and public records for each
// family, all aligned to one key width and separated by blank lines.
func dualStack() []Record {
	return []Record{
		{IP: ip("192.168.1.23"), Source: "local", Scope: "private"},
		{IP: ip("73.162.10.45"), Source: "public", Fields: asnFields(uint64(7922), comcast, "US")},
		{IP: ip("2601:647:4a00:1f2::7"), Source: "local", Fields: asnFields(uint64(7922), comcast, "US")},
		{IP: ip("2601:647:4a00:1f2::7"), Source: "public", Fields: asnFields(uint64(7922), comcast, "US")},
	}
}

// TestPrettyDualStack checks the dual-stack layout in full: local and public
// stanzas for each family, one shared key width, blank lines between stanzas.
func TestPrettyDualStack(t *testing.T) {
	row := func(k, v string) string { return k + strings.Repeat(" ", 14-len(k)) + v + "\n" }
	v6 := row("asn", "7922") + row("organization", comcast) + row("country", "US")

	want := row("ip", "192.168.1.23 (local)") + row("scope", "private") +
		"\n" +
		row("ip", "73.162.10.45 (public)") + row("asn", "7922") + row("organization", comcast) + row("country", "US") +
		"\n" +
		row("ip", "2601:647:4a00:1f2::7 (local)") + v6 +
		"\n" +
		row("ip", "2601:647:4a00:1f2::7 (public)") + v6

	got := write(t, dualStack(), Options{Format: Pretty, Missing: "-"})
	if got != want {
		t.Errorf("pretty output mismatch\n got:\n%s\nwant:\n%s", got, want)
	}
}

// TestPrettyExactText pins the exact bytes for a tiny record, so alignment
// regressions are easy to read.
func TestPrettyExactText(t *testing.T) {
	// A literal IP has no tag; width is set by the longest key present.
	got := write(t, []Record{{IP: ip("192.168.1.1"), Scope: "private"}}, Options{Format: Pretty})
	if want := "ip     192.168.1.1\nscope  private\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestPrettyMissingValues checks that looked-up fields with no data show the
// missing marker, and that the marker is configurable.
func TestPrettyMissingValues(t *testing.T) {
	recs := []Record{{
		IP:     ip("45.200.0.1"),
		Source: "example.org",
		Fields: asnFields(nil, nil, ""), // looked up, nothing found
	}}
	got := write(t, recs, Options{Format: Pretty, Missing: "-"})
	want := "ip            45.200.0.1 (example.org)\n" +
		"asn           -\n" +
		"organization  -\n" +
		"country       -\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	// A different marker is honoured.
	got = write(t, recs, Options{Format: Pretty, Missing: "n/a"})
	if !strings.Contains(got, "asn           n/a\n") {
		t.Errorf("custom missing marker not used:\n%s", got)
	}
}

// TestPrettyColor checks that color only adds styling: stripping it gives
// back the plain output exactly.
func TestPrettyColor(t *testing.T) {
	recs := dualStack()
	recs = append(recs, Record{IP: ip("45.200.0.1"), Fields: asnFields(nil, nil, nil)})

	plain := write(t, recs, Options{Format: Pretty, Missing: "-"})
	colored := write(t, recs, Options{Format: Pretty, Missing: "-", Color: true})

	if colored == plain {
		t.Fatal("Color: true produced no escape sequences")
	}
	if got := ansiRE.ReplaceAllString(colored, ""); got != plain {
		t.Errorf("color output differs from plain output once stripped\n got:\n%s\nwant:\n%s", got, plain)
	}
	for _, want := range []string{
		"\x1b[1m73.162.10.45\x1b[0m",  // IP in bold
		"\x1b[2m(public)\x1b[0m",      // origin tag dimmed
		"\x1b[2masn\x1b[0m",           // keys dimmed
		"\x1b[2m-\x1b[0m",             // missing marker dimmed
		"\x1b[1m192.168.1.23\x1b[0m ", // tag follows the bold IP
	} {
		if !strings.Contains(colored, want) {
			t.Errorf("colored output lacks %q", want)
		}
	}
	if strings.Contains(plain, "\x1b") {
		t.Error("plain output contains escape sequences")
	}
}

// Database contents are untrusted: escape sequences, newlines and bidi
// overrides must not reach the terminal.
func TestPrettyAndShortSanitizeValues(t *testing.T) {
	evil := "\x1b[31mevil\x1b[0m\nip   injected\u202Eabc"
	recs := []Record{{
		IP:     ip("1.1.1.1"),
		Source: "ho\nst\x1b",
		Fields: []Field{{"organization", evil}},
	}}

	got := write(t, recs, Options{Format: Pretty, Missing: "-"})
	if strings.ContainsAny(got, "\x1b\u202e") {
		t.Errorf("pretty output still holds control characters: %q", got)
	}
	if n := strings.Count(got, "\n"); n != 2 {
		t.Errorf("pretty output has %d lines, want 2 (injected newline?): %q", n, got)
	}
	if !strings.Contains(got, "(ho?st?)") {
		t.Errorf("source tag not sanitized: %q", got)
	}
	if !strings.Contains(got, "?[31mevil?[0m?ip   injected?abc") {
		t.Errorf("value not sanitized as expected: %q", got)
	}

	tpl, err := ParseTemplate("{organization}")
	if err != nil {
		t.Fatal(err)
	}
	got = write(t, recs, Options{Format: Short, Template: tpl, Missing: "-"})
	if want := "?[31mevil?[0m?ip   injected?abc\n"; got != want {
		t.Errorf("short output = %q, want %q", got, want)
	}
}

// TestShort checks template output, including absent values and escaped
// braces.
func TestShort(t *testing.T) {
	recs := []Record{
		{IP: ip("73.162.10.45"), Source: "public", Fields: asnFields(uint64(7922), comcast, "US")},
		{IP: ip("192.168.1.1"), Scope: "private"}, // not looked up: no fields
		{IP: ip("45.200.0.1"), Fields: asnFields(nil, nil, nil)},
	}

	tpl, err := ParseTemplate("{ip} {asn} {organization} {country}")
	if err != nil {
		t.Fatal(err)
	}
	got := write(t, recs, Options{Format: Short, Template: tpl, Missing: "-"})
	want := "73.162.10.45 7922 " + comcast + " US\n" +
		"192.168.1.1 - - -\n" +
		"45.200.0.1 - - -\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	tpl, err = ParseTemplate("{ip} [{source}] {scope} {{x}}")
	if err != nil {
		t.Fatal(err)
	}
	got = write(t, []Record{
		{IP: ip("192.168.1.23"), Source: "local", Scope: "private"},
		{IP: ip("1.1.1.1")},
	}, Options{Format: Short, Template: tpl, Missing: "-"})
	want = "192.168.1.23 [local] private {x}\n1.1.1.1 [-] - {x}\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// TestJSON checks key order, null for missing data, no HTML escaping, and
// that every line is valid JSON.
func TestJSON(t *testing.T) {
	recs := []Record{
		{IP: ip("192.168.1.23"), Source: "local", Scope: "private"},
		{IP: ip("73.162.10.45"), Source: "public", Fields: asnFields(uint64(7922), comcast, "US")},
		{IP: ip("1.1.1.1"), Fields: asnFields(uint64(13335), "A&B <C>", "AU")},
		{IP: ip("45.200.0.1"), Fields: asnFields(nil, nil, nil)},
	}
	got := write(t, recs, Options{Format: JSON})
	want := `{"ip":"192.168.1.23","source":"local","scope":"private"}` + "\n" +
		`{"ip":"73.162.10.45","source":"public","asn":7922,"organization":"` + comcast + `","country":"US"}` + "\n" +
		`{"ip":"1.1.1.1","asn":13335,"organization":"A&B <C>","country":"AU"}` + "\n" +
		`{"ip":"45.200.0.1","asn":null,"organization":null,"country":null}` + "\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	for _, line := range strings.Split(strings.TrimSuffix(got, "\n"), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Errorf("line is not valid JSON: %q: %v", line, err)
		}
	}

	// Control characters are escaped by JSON itself, so one record is one line.
	got = write(t, []Record{{IP: ip("1.1.1.1"), Fields: []Field{{"organization", "a\nb\x1b"}}}}, Options{Format: JSON})
	if n := strings.Count(got, "\n"); n != 1 {
		t.Errorf("JSON record spans %d lines: %q", n, got)
	}
}

// TestEmptyInput checks that no records produce no output in any format.
func TestEmptyInput(t *testing.T) {
	tpl, _ := ParseTemplate("{ip}")
	for _, o := range []Options{
		{Format: Pretty}, {Format: JSON}, {Format: Short, Template: tpl},
	} {
		if got := write(t, nil, o); got != "" {
			t.Errorf("%v: output for no records = %q, want empty", o.Format, got)
		}
	}
}

// failWriter is an io.Writer whose Write always fails.
type failWriter struct{}

// Write always fails.
func (failWriter) Write([]byte) (int, error) { return 0, errors.New("boom") }

// TestWriteErrors checks the error paths: a missing template, an unknown
// format, a failing writer, and a value JSON cannot encode (which must leave
// the output empty).
func TestWriteErrors(t *testing.T) {
	recs := []Record{{IP: ip("1.1.1.1")}}

	if err := Write(&bytes.Buffer{}, recs, Options{Format: Short}); err == nil {
		t.Error("short format without a template should fail")
	}
	if err := Write(&bytes.Buffer{}, recs, Options{Format: Format(99)}); err == nil {
		t.Error("unknown format should fail")
	}
	if err := Write(failWriter{}, recs, Options{Format: Pretty}); err == nil || err.Error() != "boom" {
		t.Errorf("writer error not returned, got %v", err)
	}

	// A value JSON cannot encode fails the whole call and writes nothing.
	var b bytes.Buffer
	bad := []Record{
		{IP: ip("1.1.1.1"), Fields: []Field{{"ok", "fine"}}},
		{IP: ip("8.8.8.8"), Fields: []Field{{"bad", make(chan int)}}},
	}
	if err := Write(&b, bad, Options{Format: JSON}); err == nil {
		t.Error("unencodable value should fail")
	}
	if b.Len() != 0 {
		t.Errorf("partial output written on failure: %q", b.String())
	}
}

// TestFormatValue checks how each Go type found in a database record is
// shown as text.
func TestFormatValue(t *testing.T) {
	tests := []struct {
		in   any
		want string
		ok   bool
	}{
		{nil, "", false},
		{"", "", false},
		{"US", "US", true},
		{true, "true", true},
		{uint64(13335), "13335", true},
		{uint32(7), "7", true},
		{int(-3), "-3", true},
		{1.5, "1.5", true},
		{100000000.0, "100000000", true},
		{float32(0.25), "0.25", true},
		{[]string{"a", "b"}, `["a","b"]`, true},
		{map[string]any{"en": "x"}, `{"en":"x"}`, true},
		{"a\x00b", "a?b", true},
	}
	for _, tt := range tests {
		got, ok := format(tt.in)
		if got != tt.want || ok != tt.ok {
			t.Errorf("format(%#v) = (%q, %v), want (%q, %v)", tt.in, got, ok, tt.want, tt.ok)
		}
	}
}

// TestParseFormat checks that every format name round-trips and that
// anything else is rejected.
func TestParseFormat(t *testing.T) {
	for _, s := range []string{"pretty", "json", "short"} {
		f, err := ParseFormat(s)
		if err != nil {
			t.Errorf("ParseFormat(%q): %v", s, err)
			continue
		}
		if f.String() != s {
			t.Errorf("round trip: %q -> %v -> %q", s, f, f.String())
		}
	}
	for _, s := range []string{"", "Pretty", "yaml"} {
		if _, err := ParseFormat(s); err == nil {
			t.Errorf("ParseFormat(%q) succeeded, want error", s)
		}
	}
}

// TestResolveColor checks the auto, always and never rules, including
// NO_COLOR.
func TestResolveColor(t *testing.T) {
	tests := []struct {
		mode           string
		isTTY, noColor bool
		want           bool
		wantErr        bool
	}{
		{"always", false, true, true, false},
		{"never", true, false, false, false},
		{"auto", true, false, true, false},
		{"auto", false, false, false, false},
		{"auto", true, true, false, false},
		{"sometimes", true, false, false, true},
		{"", true, false, false, true},
	}
	for _, tt := range tests {
		got, err := ResolveColor(tt.mode, tt.isTTY, tt.noColor)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("ResolveColor(%q, tty=%v, nocolor=%v) = (%v, %v), want (%v, err=%v)",
				tt.mode, tt.isTTY, tt.noColor, got, err, tt.want, tt.wantErr)
		}
	}
}

// TestNames checks the field-name rules and the reserved built-in names.
func TestNames(t *testing.T) {
	for _, s := range []string{"ip", "asn", "country", "a1", "x_y", "organization"} {
		if !ValidName(s) {
			t.Errorf("ValidName(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"", "1a", "_a", "Asn", "a-b", "a b", "a.b", "é"} {
		if ValidName(s) {
			t.Errorf("ValidName(%q) = true, want false", s)
		}
	}
	for _, s := range []string{"ip", "scope", "source"} {
		if !IsReserved(s) {
			t.Errorf("IsReserved(%q) = false, want true", s)
		}
	}
	for _, s := range []string{"asn", "country", "IP", ""} {
		if IsReserved(s) {
			t.Errorf("IsReserved(%q) = true, want false", s)
		}
	}
}

// TestJSONEscapesBidi checks that bidirectional control characters in values
// and in field names come out as \u escapes, which parse back to the same text.
func TestJSONEscapesBidi(t *testing.T) {
	name := "k\u202e"
	rec := Record{IP: netip.MustParseAddr("1.1.1.1"), Fields: []Field{
		{Name: "org", Value: "a\u202ab\u202ec\u2066d\u2069e"},
		{Name: name, Value: 1},
	}}
	var b bytes.Buffer
	if err := Write(&b, []Record{rec}, Options{Format: JSON}); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	for _, r := range "\u202a\u202e\u2066\u2069" {
		if strings.ContainsRune(got, r) {
			t.Errorf("raw U+%04X in %q", r, got)
		}
	}
	want := `{"ip":"1.1.1.1","org":"a\u202ab\u202ec\u2066d\u2069e","k\u202e":1}` + "\n"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	var back map[string]any
	if err := json.Unmarshal(b.Bytes(), &back); err != nil || back["org"] != "a\u202ab\u202ec\u2066d\u2069e" || back[name] != float64(1) {
		t.Errorf("round trip failed: %v, %v", back, err)
	}
}
