// example_test.go holds runnable examples. go test checks their output and
// godoc shows them as usage documentation.

package render_test

import (
	"net/netip"
	"os"

	"github.com/golestan-dev/checkip/internal/render"
)

// ExampleWrite shows the pretty format: one stanza per record, with an origin
// tag after the IP.
func ExampleWrite() {
	recs := []render.Record{
		{
			IP:     netip.MustParseAddr("192.168.1.23"),
			Source: "local",
			Scope:  "private",
		},
		{
			IP:     netip.MustParseAddr("73.162.10.45"),
			Source: "public",
			Fields: []render.Field{{Name: "asn", Value: uint64(7922)}, {Name: "country", Value: "US"}},
		},
	}
	_ = render.Write(os.Stdout, recs, render.Options{Format: render.Pretty, Missing: "-"})
	// Output:
	// ip       192.168.1.23 (local)
	// scope    private
	//
	// ip       73.162.10.45 (public)
	// asn      7922
	// country  US
}

// ExampleWrite_short shows the one-line format driven by a template.
func ExampleWrite_short() {
	tpl, _ := render.ParseTemplate("{ip} {asn} {country}")
	recs := []render.Record{
		{IP: netip.MustParseAddr("1.1.1.1"), Fields: []render.Field{{Name: "asn", Value: uint64(13335)}, {Name: "country", Value: "AU"}}},
		{IP: netip.MustParseAddr("192.168.1.1"), Scope: "private"},
	}
	_ = render.Write(os.Stdout, recs, render.Options{Format: render.Short, Template: tpl, Missing: "-"})
	// Output:
	// 1.1.1.1 13335 AU
	// 192.168.1.1 - -
}
