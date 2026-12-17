// duration_test.go tests the Duration type, including the "d" unit.

package config

import (
	"testing"
	"time"
)

// TestParseDuration covers Go syntax, the day unit and the rejects.
func TestParseDuration(t *testing.T) {
	ok := map[string]time.Duration{
		"3s":     3 * time.Second,
		"1h30m":  90 * time.Minute,
		"250ms":  250 * time.Millisecond,
		"0":      0,
		"0s":     0,
		"45d":    45 * 24 * time.Hour,
		"0d":     0,
		"1d":     24 * time.Hour,
		"36500d": 36500 * 24 * time.Hour,
	}
	for in, want := range ok {
		got, err := parseDuration(in)
		if err != nil || got != want {
			t.Errorf("parseDuration(%q) = %v, %v; want %v", in, got, err, want)
		}
	}

	bad := []string{"", "d", "-1d", "1.5d", "36501d", "99999999999999999999d", "1d2h", "-3s", "-1ns", "3", "abc", " 3s", "3 s", "1w"}
	for _, in := range bad {
		if got, err := parseDuration(in); err == nil {
			t.Errorf("parseDuration(%q) = %v, want error", in, got)
		}
	}
}

// TestDurationMethods covers the small accessors and UnmarshalText.
func TestDurationMethods(t *testing.T) {
	var d Duration
	if err := d.UnmarshalText([]byte("2m")); err != nil {
		t.Fatal(err)
	}
	if d.Std() != 2*time.Minute || d.String() != "2m0s" {
		t.Errorf("got %v / %q", d.Std(), d.String())
	}
	// A failed parse must leave the value untouched.
	if err := d.UnmarshalText([]byte("bogus")); err == nil {
		t.Error("want error")
	}
	if d.Std() != 2*time.Minute {
		t.Errorf("failed UnmarshalText changed the value to %v", d)
	}
}
