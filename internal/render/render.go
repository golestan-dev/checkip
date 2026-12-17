// Package render writes lookup results as aligned text, one-line text or JSON.
//
// Every result is a flat record. The pretty format prints one stanza per
// record, separated by blank lines, with an optional origin tag after the IP:
//
//	ip            73.162.10.45 (public)
//	asn           7922
//	organization  Comcast Cable Communications, LLC
//	country       US
package render

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Names with a built-in meaning in output and templates. Database fields must
// not use them.
const (
	keyIP     = "ip"
	keyScope  = "scope"
	keySource = "source"
)

// IsReserved reports whether name is built in (ip, scope, source).
func IsReserved(name string) bool {
	switch name {
	case keyIP, keyScope, keySource:
		return true
	}
	return false
}

// ValidName reports whether name is a legal field or placeholder name:
// a lowercase letter followed by lowercase letters, digits or underscores.
func ValidName(name string) bool {
	if name == "" || name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

// Format selects an output style.
type Format int

const (
	// The output formats. The zero value is Pretty.
	Pretty Format = iota // aligned key/value stanzas
	JSON                 // one JSON object per line
	Short                // one line per record, driven by a template
)

// ParseFormat converts "pretty", "json" or "short" to a Format.
func ParseFormat(s string) (Format, error) {
	switch s {
	case "pretty":
		return Pretty, nil
	case "json":
		return JSON, nil
	case "short":
		return Short, nil
	}
	return 0, fmt.Errorf("unknown format %q (want pretty, json or short)", s)
}

// String returns the format's name, as accepted by ParseFormat.
func (f Format) String() string {
	switch f {
	case Pretty:
		return "pretty"
	case JSON:
		return "json"
	case Short:
		return "short"
	}
	return "Format(" + strconv.Itoa(int(f)) + ")"
}

// Field is one value taken from a database record.
type Field struct {
	Name  string
	Value any // nil means the database had no data for this field
}

// Record is the result for one address.
type Record struct {
	IP netip.Addr

	// Source says where the address came from: "local", "public", or the
	// hostname it was resolved from. It is empty when the user supplied the
	// IP literally.
	Source string

	// Scope explains why the address is not globally routable ("private",
	// "loopback", ...). It is empty for a global address.
	Scope string

	// Fields holds the database values in display order. Addresses that were
	// not looked up (non-global ones) have no Fields at all, while a looked-up
	// address with no data has Fields whose Value is nil.
	Fields []Field
}

// Options controls Write.
type Options struct {
	Format   Format
	Color    bool      // ANSI styling, pretty format only
	Template *Template // required for Short
	Missing  string    // shown for absent values in pretty and short output
}

// ResolveColor turns a color mode (auto, always, never) into a yes or no.
// In auto mode color is used only on a terminal and when NO_COLOR is unset.
func ResolveColor(mode string, isTTY, noColor bool) (bool, error) {
	switch mode {
	case "always":
		return true, nil
	case "never":
		return false, nil
	case "auto":
		return isTTY && !noColor, nil
	}
	return false, fmt.Errorf("unknown color mode %q (want auto, always or never)", mode)
}

// Write renders recs to w. The output is built in memory first so w gets a
// single Write call, and nothing is written when rendering fails.
func Write(w io.Writer, recs []Record, o Options) error {
	var b bytes.Buffer
	switch o.Format {
	case Pretty:
		writePretty(&b, recs, o)
	case JSON:
		if err := writeJSON(&b, recs); err != nil {
			return err
		}
	case Short:
		if o.Template == nil {
			return errors.New("render: short format needs a template")
		}
		for _, r := range recs {
			o.Template.write(&b, r, o.Missing)
			b.WriteByte('\n')
		}
	default:
		return fmt.Errorf("render: unknown format %d", int(o.Format))
	}
	if b.Len() == 0 {
		return nil
	}
	_, err := w.Write(b.Bytes())
	return err
}

const (
	// ANSI escape sequences used when Options.Color is set.
	ansiReset = "\x1b[0m"
	ansiBold  = "\x1b[1m"
	ansiDim   = "\x1b[2m"
)

// writePretty writes one stanza per record, separated by blank lines. The key
// column is as wide as the longest key in the whole output, so every stanza
// lines up with every other.
func writePretty(b *bytes.Buffer, recs []Record, o Options) {
	width := 0
	for _, r := range recs {
		width = max(width, len(keyIP))
		if r.Scope != "" {
			width = max(width, len(keyScope))
		}
		for _, f := range r.Fields {
			width = max(width, utf8.RuneCountInString(f.Name))
		}
	}
	// Two spaces between the longest key and its value.
	width += 2

	// style wraps s in an ANSI code when color is on, and leaves it alone
	// otherwise (an empty string stays empty, with no stray escape codes).
	style := func(code, s string) string {
		if !o.Color || s == "" {
			return s
		}
		return code + s + ansiReset
	}
	// row writes one "key  value" line, padding the key to the shared width.
	row := func(key, value string) {
		b.WriteString(style(ansiDim, key))
		b.WriteString(strings.Repeat(" ", width-utf8.RuneCountInString(key)))
		b.WriteString(value)
		b.WriteByte('\n')
	}

	for i, r := range recs {
		if i > 0 {
			b.WriteByte('\n')
		}
		ip := style(ansiBold, r.IP.String())
		if r.Source != "" {
			ip += " " + style(ansiDim, "("+clean(r.Source)+")")
		}
		row(keyIP, ip)
		if r.Scope != "" {
			row(keyScope, clean(r.Scope))
		}
		for _, f := range r.Fields {
			v, ok := format(f.Value)
			if !ok {
				v = style(ansiDim, clean(o.Missing))
			}
			row(clean(f.Name), v)
		}
	}
}

// writeJSON writes one JSON object per record, one per line. Keys come out in
// a fixed order: ip, source, scope, then the database fields in display order.
// It returns before writing anything if a value cannot be encoded.
func writeJSON(b *bytes.Buffer, recs []Record) error {
	// member is a key/value pair. A slice of them keeps the key order, which a
	// map would lose.
	type member struct {
		key string
		val any
	}
	for _, r := range recs {
		members := []member{{keyIP, r.IP.String()}}
		if r.Source != "" {
			members = append(members, member{keySource, r.Source})
		}
		if r.Scope != "" {
			members = append(members, member{keyScope, r.Scope})
		}
		for _, f := range r.Fields {
			members = append(members, member{f.Name, f.Value})
		}

		b.WriteByte('{')
		for i, m := range members {
			if i > 0 {
				b.WriteByte(',')
			}
			k, err := marshal(m.key)
			if err != nil {
				return err
			}
			v, err := marshal(m.val)
			if err != nil {
				return fmt.Errorf("render: field %q: %w", m.key, err)
			}
			b.Write(k)
			b.WriteByte(':')
			b.Write(v)
		}
		b.WriteString("}\n")
	}
	return nil
}

// bidiEscaper rewrites the bidirectional embedding, override and isolate
// characters as JSON \u escapes. Go's encoder leaves them as raw text, which
// would reorder what a terminal shows when the JSON is printed unfiltered.
var bidiEscaper = func() *strings.Replacer {
	var pairs []string
	for r := rune(0x202A); r <= 0x202E; r++ {
		pairs = append(pairs, string(r), fmt.Sprintf(`\u%04x`, r))
	}
	for r := rune(0x2066); r <= 0x2069; r++ {
		pairs = append(pairs, string(r), fmt.Sprintf(`\u%04x`, r))
	}
	return strings.NewReplacer(pairs...)
}()

// marshal is json.Marshal without HTML escaping, so "A&B" stays readable, and
// with the bidi characters escaped (see bidiEscaper). The text outside string
// values never contains those characters, so replacing over the whole output
// is safe.
func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return []byte(bidiEscaper.Replace(string(bytes.TrimRight(buf.Bytes(), "\n")))), nil
}

// format turns a database value into display text. The bool is false when
// there is nothing to show (nil or an empty string).
func format(v any) (string, bool) {
	switch x := v.(type) {
	case nil:
		return "", false
	case string:
		if x == "" {
			return "", false
		}
		return clean(x), true
	case bool:
		return strconv.FormatBool(x), true
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return fmt.Sprint(x), true
	case float32:
		return strconv.FormatFloat(float64(x), 'f', -1, 32), true
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	default:
		j, err := marshal(x)
		if err != nil {
			return clean(fmt.Sprint(x)), true
		}
		return clean(string(j)), true
	}
}

// clean makes s safe to print on a terminal. Database contents are untrusted,
// and a record could carry escape sequences or bidirectional overrides meant
// to rewrite what the user sees. Control characters and the bidi
// embedding/override/isolate characters become '?'.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r):
			return '?'
		case r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069:
			return '?'
		}
		return r
	}, s)
}
