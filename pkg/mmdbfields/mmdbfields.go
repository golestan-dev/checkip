// Package mmdbfields reads values out of decoded MMDB records by dotted path.
//
// A record decoded into an `any` is a tree of map[string]any, []any and
// scalars. Paths name a way down that tree: "country.iso_code" is the
// iso_code key of the country map, and "subdivisions.0.iso_code" is the first
// element of the subdivisions array. The package has no dependency on any
// MMDB library; it only walks the generic values such libraries produce.
package mmdbfields

import (
	"sort"
	"strconv"
	"strings"
)

// Get returns the value at the dotted path in record. ok is false when any
// step is missing, is not a container, or the path is empty or has an empty
// segment. The value may itself be a map or slice.
func Get(record any, path string) (value any, ok bool) {
	if path == "" {
		return nil, false
	}
	cur := record
	for _, seg := range strings.Split(path, ".") {
		switch node := cur.(type) {
		case map[string]any:
			next, found := node[seg]
			if !found {
				return nil, false
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(seg)
			// Reject "+1", "-0" and "01" style spellings: only the plain
			// decimal form that Flatten produces is an index.
			if err != nil || i < 0 || i >= len(node) || strconv.Itoa(i) != seg {
				return nil, false
			}
			cur = node[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

// Pair is one scalar value together with the dotted path that leads to it.
type Pair struct {
	Path  string
	Value any
}

// Flatten lists every scalar in record with its dotted path. Map keys are
// visited in sorted order and array elements in index order, so the result is
// the same on every run. Empty maps and arrays contribute nothing, and a
// record that is itself a scalar yields a single pair with an empty path.
func Flatten(record any) []Pair {
	var out []Pair
	walk(&out, "", record)
	return out
}

// walk appends the scalars under v, whose own path is prefix.
func walk(out *[]Pair, prefix string, v any) {
	join := func(seg string) string {
		if prefix == "" {
			return seg
		}
		return prefix + "." + seg
	}
	switch node := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(node))
		for k := range node {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			walk(out, join(k), node[k])
		}
	case []any:
		for i, e := range node {
			walk(out, join(strconv.Itoa(i)), e)
		}
	default:
		*out = append(*out, Pair{Path: prefix, Value: v})
	}
}
