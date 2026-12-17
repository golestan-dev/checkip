// template_test.go tests template parsing: accepted syntax, the placeholder
// names reported, the text produced and the errors for malformed input.

package render

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

// TestParseTemplateOK checks the placeholder names a template reports and
// the text it renders, including escaped braces.
func TestParseTemplateOK(t *testing.T) {
	r := Record{IP: ip("1.1.1.1"), Fields: []Field{{"asn", uint64(13335)}}}
	tests := []struct {
		tpl       string
		wantNames []string
		wantText  string
	}{
		{"", nil, ""},
		{"plain text", nil, "plain text"},
		{"{ip}", []string{"ip"}, "1.1.1.1"},
		{"{ip} {asn} {ip}", []string{"ip", "asn"}, "1.1.1.1 13335 1.1.1.1"},
		{"{{literal}}", nil, "{literal}"},
		{"a{{b}}c{ip}", []string{"ip"}, "a{b}c1.1.1.1"},
		{"{{{ip}}}", []string{"ip"}, "{1.1.1.1}"},
		{"{asn}/{country}", []string{"asn", "country"}, "13335/-"},
		{"tab\t{ip}", []string{"ip"}, "tab\t1.1.1.1"},
	}
	for _, tt := range tests {
		tpl, err := ParseTemplate(tt.tpl)
		if err != nil {
			t.Errorf("ParseTemplate(%q): %v", tt.tpl, err)
			continue
		}
		if got := tpl.Names(); !reflect.DeepEqual(got, tt.wantNames) {
			t.Errorf("ParseTemplate(%q).Names() = %v, want %v", tt.tpl, got, tt.wantNames)
		}
		var b bytes.Buffer
		tpl.write(&b, r, "-")
		if b.String() != tt.wantText {
			t.Errorf("template %q rendered %q, want %q", tt.tpl, b.String(), tt.wantText)
		}
	}
}

// TestParseTemplateErrors checks that malformed templates are rejected with
// a "template: " error.
func TestParseTemplateErrors(t *testing.T) {
	for _, s := range []string{
		"{",
		"{ip",
		"}",
		"a}b",
		"{}",
		"{Foo}",
		"{a b}",
		"{1a}",
		"{a{b}",
		"{{ip}", // literal "{", then "ip", then a lone "}"
		"{ip}}", // a lone "}" after the placeholder
		"{ip}{", // trailing "{"
		"{a-b}",
		"{ ip }",
	} {
		if _, err := ParseTemplate(s); err == nil {
			t.Errorf("ParseTemplate(%q) succeeded, want error", s)
		} else if !strings.HasPrefix(err.Error(), "template: ") {
			t.Errorf("ParseTemplate(%q) error %q lacks the %q prefix", s, err, "template: ")
		}
	}
}
