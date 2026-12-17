// Command gen writes the small MMDB fixtures used by the geodb tests.
//
// It lives in its own module (see go.mod) so that github.com/maxmind/mmdbwriter
// never becomes a dependency of checkip itself. The generated files are
// committed, so this only needs running when a fixture changes:
//
//	cd internal/geodb/testdata/gen && go run . ..
//
// The data is made up but shaped like the sapics/ip-location-db files that
// checkip uses by default. The build time is fixed so output is reproducible.
package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"
)

// buildEpoch is 2025-01-01T00:00:00Z. Tests compute staleness against it.
const buildEpoch = 1735689600

// entry is one network and its record.
type entry struct {
	cidr string
	data mmdbtype.DataType
}

// m and s keep the data below readable.
type m = mmdbtype.Map

func s(v string) mmdbtype.String { return mmdbtype.String(v) }

// write builds one database file in dir.
func write(dir, name, dbType string, ipVersion int, entries []entry) error {
	w, err := mmdbwriter.New(mmdbwriter.Options{
		DatabaseType: dbType,
		IPVersion:    ipVersion,
		RecordSize:   24,
		BuildEpoch:   buildEpoch,
	})
	if err != nil {
		return err
	}
	for _, e := range entries {
		_, n, err := net.ParseCIDR(e.cidr)
		if err != nil {
			return err
		}
		if err := w.Insert(n, e.data); err != nil {
			return fmt.Errorf("%s %s: %w", name, e.cidr, err)
		}
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	if _, err := w.WriteTo(f); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func asn(n uint32, org string) m {
	return m{"autonomous_system_number": mmdbtype.Uint32(n), "autonomous_system_organization": s(org)}
}

func country(code string) m { return m{"country": m{"iso_code": s(code)}} }

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: gen DIR")
		os.Exit(2)
	}
	dir := os.Args[1]

	files := []struct {
		name, dbType string
		ipv          int
		entries      []entry
	}{
		{"asn.mmdb", "Test-ASN", 6, []entry{
			{"1.1.1.0/24", asn(13335, "Cloudflare, Inc.")},
			{"8.8.8.0/24", asn(15169, "Google LLC")},
			{"9.9.9.0/24", asn(19281, "Quad9")},
			{"2606:4700::/32", asn(13335, "Cloudflare, Inc.")},
			// An organization name with a terminal escape sequence and a
			// right-to-left override, to test output sanitising.
			{"5.5.5.0/24", asn(64500, "Evil\x1b[31m Corp \u202egnp.exe")},
		}},
		{"country.mmdb", "Test-Country", 6, []entry{
			{"1.1.1.0/24", country("AU")},
			{"8.8.8.0/24", country("US")},
			{"9.9.9.0/24", country("CH")},
			{"2606:4700::/32", country("US")},
		}},
		// A rich record: nested maps, an array, a float, a bool and an
		// integer, for whole-record mode and path lookups.
		{"city.mmdb", "Test-City", 6, []entry{
			{"8.8.8.0/24", m{
				"city":         m{"names": m{"en": s("Mountain View")}},
				"country":      m{"iso_code": s("US"), "geoname_id": mmdbtype.Uint32(6252001)},
				"location":     m{"latitude": mmdbtype.Float64(37.386), "longitude": mmdbtype.Float64(-122.0838)},
				"subdivisions": mmdbtype.Slice{m{"iso_code": s("CA")}, m{"iso_code": s("X1")}},
				"traits":       m{"is_anycast": mmdbtype.Bool(true)},
			}},
		}},
		// An IPv4-only tree: IPv6 lookups must not be an error.
		{"ipv4only.mmdb", "Test-IPv4", 4, []entry{
			{"1.1.1.0/24", asn(13335, "Cloudflare, Inc.")},
		}},
	}
	for _, f := range files {
		if err := write(dir, f.name, f.dbType, f.ipv, f.entries); err != nil {
			fmt.Fprintln(os.Stderr, "gen:", err)
			os.Exit(1)
		}
	}
}
