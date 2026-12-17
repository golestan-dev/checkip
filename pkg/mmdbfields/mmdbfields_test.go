// mmdbfields_test.go tests path lookup and flattening on hand-built records.

package mmdbfields

import (
	"reflect"
	"testing"
)

// record is shaped like a decoded GeoIP2 city record.
var record = map[string]any{
	"country":      map[string]any{"iso_code": "US", "geoname_id": uint32(6252001)},
	"subdivisions": []any{map[string]any{"iso_code": "CA"}, map[string]any{"iso_code": "NV"}},
	"location":     map[string]any{"latitude": 37.386},
	"is_anycast":   true,
	"empty_map":    map[string]any{},
	"empty_list":   []any{},
	"nothing":      nil,
}

// TestGet covers hits, misses and every malformed path.
func TestGet(t *testing.T) {
	hits := map[string]any{
		"country.iso_code":        "US",
		"country.geoname_id":      uint32(6252001),
		"subdivisions.0.iso_code": "CA",
		"subdivisions.1.iso_code": "NV",
		"location.latitude":       37.386,
		"is_anycast":              true,
		"nothing":                 nil, // present, and nil
		"subdivisions.0":          map[string]any{"iso_code": "CA"},
	}
	for path, want := range hits {
		got, ok := Get(record, path)
		if !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("Get(%q) = %v, %v; want %v, true", path, got, ok, want)
		}
	}

	misses := []string{
		"", ".", "country.", ".country", "country..iso_code",
		"missing", "country.missing", "country.iso_code.deeper", // a string has no children
		"subdivisions.2.iso_code", "subdivisions.-1", "subdivisions.01", "subdivisions.+1",
		"subdivisions.x", "subdivisions.0.missing", "is_anycast.x",
	}
	for _, path := range misses {
		if got, ok := Get(record, path); ok {
			t.Errorf("Get(%q) = %v, true; want a miss", path, got)
		}
	}

	if _, ok := Get(nil, "a"); ok {
		t.Error("Get on a nil record should miss")
	}
	if _, ok := Get("scalar", "a"); ok {
		t.Error("Get on a scalar record should miss")
	}
}

// TestFlatten checks order, paths, and the empty containers.
func TestFlatten(t *testing.T) {
	got := Flatten(record)
	want := []Pair{
		{"country.geoname_id", uint32(6252001)},
		{"country.iso_code", "US"},
		{"is_anycast", true},
		{"location.latitude", 37.386},
		{"nothing", nil},
		{"subdivisions.0.iso_code", "CA"},
		{"subdivisions.1.iso_code", "NV"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Flatten =\n%v\nwant\n%v", got, want)
	}
}

// TestFlattenRoundTrip checks that every flattened path leads back to its
// value through Get, which is how the two functions must agree.
func TestFlattenRoundTrip(t *testing.T) {
	for _, p := range Flatten(record) {
		got, ok := Get(record, p.Path)
		if !ok || !reflect.DeepEqual(got, p.Value) {
			t.Errorf("Get(%q) = %v, %v; Flatten said %v", p.Path, got, ok, p.Value)
		}
	}
}

// TestFlattenEdges covers records that are not maps, and large arrays whose
// indexes must not be sorted as text.
func TestFlattenEdges(t *testing.T) {
	if got := Flatten("x"); !reflect.DeepEqual(got, []Pair{{"", "x"}}) {
		t.Errorf("scalar: %v", got)
	}
	if got := Flatten(nil); !reflect.DeepEqual(got, []Pair{{"", nil}}) {
		t.Errorf("nil: %v", got)
	}
	if got := Flatten(map[string]any{}); len(got) != 0 {
		t.Errorf("empty map: %v", got)
	}

	list := make([]any, 12)
	for i := range list {
		list[i] = i
	}
	got := Flatten(map[string]any{"a": list})
	for i, p := range got {
		if p.Value != i {
			t.Fatalf("element %d came out as %v: indexes are not in numeric order", i, p)
		}
	}
}
