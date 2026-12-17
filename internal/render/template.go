// template.go parses and evaluates the one-line templates behind the short
// output format, e.g. "{ip} {asn} {country}".

package render

import (
	"bytes"
	"fmt"
	"strings"
)

// Template is a parsed one-line output template such as
// "{ip} {asn} {organization} {country}".
//
// A placeholder is {name}. Use {{ and }} for literal braces. The built-in
// names are ip, scope and source; any other name refers to a database field.
type Template struct {
	parts []part
}

// part is one piece of a parsed template: literal text, or a placeholder.
type part struct {
	lit  string // literal text, when name is empty
	name string // placeholder name
}

// ParseTemplate parses s. It checks the syntax and the shape of each name but
// not whether a name exists; use Names for that.
func ParseTemplate(s string) (*Template, error) {
	var (
		t   Template
		lit strings.Builder
	)
	// flush stores the literal text collected so far as a part.
	flush := func() {
		if lit.Len() > 0 {
			t.parts = append(t.parts, part{lit: lit.String()})
			lit.Reset()
		}
	}

	// Scan byte by byte. "{{" and "}}" are escaped braces, "{name}" is a
	// placeholder, and any other brace is a syntax error.
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c == '{' && i+1 < len(s) && s[i+1] == '{':
			lit.WriteByte('{')
			i += 2
		case c == '}' && i+1 < len(s) && s[i+1] == '}':
			lit.WriteByte('}')
			i += 2
		case c == '{':
			end := strings.IndexByte(s[i:], '}')
			if end < 0 {
				return nil, fmt.Errorf("template: unterminated %q at offset %d", "{", i)
			}
			name := s[i+1 : i+end]
			if !ValidName(name) {
				return nil, fmt.Errorf("template: invalid placeholder %q at offset %d", s[i:i+end+1], i)
			}
			flush()
			t.parts = append(t.parts, part{name: name})
			i += end + 1
		case c == '}':
			return nil, fmt.Errorf("template: unmatched %q at offset %d", "}", i)
		default:
			lit.WriteByte(c)
			i++
		}
	}
	flush()
	return &t, nil
}

// Names returns the distinct placeholder names in order of first use.
func (t *Template) Names() []string {
	var names []string
	seen := map[string]bool{}
	for _, p := range t.parts {
		if p.name != "" && !seen[p.name] {
			seen[p.name] = true
			names = append(names, p.name)
		}
	}
	return names
}

// write appends the template to b, filled in from r. Missing values are
// shown as the missing marker.
func (t *Template) write(b *bytes.Buffer, r Record, missing string) {
	for _, p := range t.parts {
		if p.name == "" {
			b.WriteString(p.lit)
		} else {
			b.WriteString(value(r, p.name, missing))
		}
	}
}

// value returns the display text for one placeholder. Anything absent, from a
// global address with no record to a field that was never looked up, shows as
// missing.
func value(r Record, name, missing string) string {
	switch name {
	case keyIP:
		return r.IP.String()
	case keyScope:
		if r.Scope != "" {
			return clean(r.Scope)
		}
	case keySource:
		if r.Source != "" {
			return clean(r.Source)
		}
	default:
		for _, f := range r.Fields {
			if f.Name == name {
				if s, ok := format(f.Value); ok {
					return s
				}
				break
			}
		}
	}
	return clean(missing)
}
