// discover_test.go tests config file discovery, loading and `config init`.

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// env builds a Getenv from a map, so tests never touch the real environment.
func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// write creates a file (and its directories) under dir and returns its path.
func write(t *testing.T, dir, rel, content string) string {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestUserPath checks the XDG rules, including that a relative value is ignored.
func TestUserPath(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"xdg", map[string]string{"XDG_CONFIG_HOME": "/x/cfg", "HOME": "/home/u"}, "/x/cfg/checkip/config.toml"},
		{"home", map[string]string{"HOME": "/home/u"}, "/home/u/.config/checkip/config.toml"},
		{"relative xdg ignored", map[string]string{"XDG_CONFIG_HOME": "cfg", "HOME": "/home/u"}, "/home/u/.config/checkip/config.toml"},
		{"empty xdg", map[string]string{"XDG_CONFIG_HOME": "", "HOME": "/home/u"}, "/home/u/.config/checkip/config.toml"},
		{"relative home", map[string]string{"HOME": "u"}, ""},
		{"nothing", nil, ""},
	}
	for _, tc := range cases {
		l := Locator{Getenv: env(tc.env)}
		if got := l.UserPath(); got != tc.want {
			t.Errorf("%s: UserPath() = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestFindOrder checks that each location wins over the ones after it.
func TestFindOrder(t *testing.T) {
	dir := t.TempDir()
	flag := write(t, dir, "flag.toml", "")
	fromEnv := write(t, dir, "env.toml", "")
	user := write(t, dir, "xdg/checkip/config.toml", "")
	system := write(t, dir, "etc/checkip.toml", "")
	vars := map[string]string{"XDG_CONFIG_HOME": filepath.Join(dir, "xdg"), "CHECKIP_CONFIG": fromEnv}
	l := Locator{Getenv: env(vars), System: system}

	steps := []struct {
		explicit string
		want     string
		drop     string // file to delete afterwards, to reveal the next one
	}{
		{flag, flag, ""},       // -c beats $CHECKIP_CONFIG
		{"", fromEnv, fromEnv}, // $CHECKIP_CONFIG beats the user file
		{"", user, user},       // the user file beats the system one
		{"", system, system},   // the system file is the last resort
		{"", "", ""},           // nothing: built-in defaults
	}
	for i, s := range steps {
		got, err := l.Find(s.explicit)
		if err != nil || got != s.want {
			t.Fatalf("step %d: Find(%q) = %q, %v; want %q", i, s.explicit, got, err, s.want)
		}
		if s.drop != "" {
			if s.drop == fromEnv {
				delete(vars, "CHECKIP_CONFIG")
			}
			if err := os.Remove(s.drop); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// TestFindErrors covers the cases that must fail instead of falling through.
func TestFindErrors(t *testing.T) {
	dir := t.TempDir()
	system := write(t, dir, "etc.toml", "")

	t.Run("missing explicit", func(t *testing.T) {
		l := Locator{Getenv: env(nil), System: system}
		_, err := l.Find(filepath.Join(dir, "nope.toml"))
		if err == nil || !strings.Contains(err.Error(), "nope.toml") {
			t.Errorf("err = %v, want one naming nope.toml", err)
		}
	})
	t.Run("missing env path", func(t *testing.T) {
		l := Locator{Getenv: env(map[string]string{"CHECKIP_CONFIG": filepath.Join(dir, "gone.toml")}), System: system}
		if _, err := l.Find(""); err == nil {
			t.Error("a missing $CHECKIP_CONFIG must be an error, not fall back to other files")
		}
	})
	t.Run("explicit directory", func(t *testing.T) {
		l := Locator{Getenv: env(nil), System: system}
		_, err := l.Find(dir)
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("user path is a directory", func(t *testing.T) {
		d := t.TempDir()
		if err := os.MkdirAll(filepath.Join(d, "xdg/checkip/config.toml"), 0o755); err != nil {
			t.Fatal(err)
		}
		l := Locator{Getenv: env(map[string]string{"XDG_CONFIG_HOME": filepath.Join(d, "xdg")}), System: system}
		if _, err := l.Find(""); err == nil {
			t.Error("an unusable user config must be reported, not silently skipped for the system one")
		}
	})
	t.Run("missing user falls back to system", func(t *testing.T) {
		l := Locator{Getenv: env(map[string]string{"XDG_CONFIG_HOME": filepath.Join(dir, "other")}), System: system}
		if got, err := l.Find(""); err != nil || got != system {
			t.Errorf("Find = %q, %v; want %q", got, err, system)
		}
	})
}

// TestLoad covers an existing file, a missing one, a broken one, and the
// empty path that means "built-in defaults".
func TestLoad(t *testing.T) {
	dir := t.TempDir()

	c, err := Load("")
	if err != nil || c.Source != "" {
		t.Errorf("Load(\"\") = %+v, %v; want the defaults", c, err)
	}

	good := write(t, dir, "good.toml", `timeout = "7s"`)
	c, err = Load(good)
	if err != nil || c.Timeout.Std().Seconds() != 7 || c.Source != good {
		t.Errorf("Load(good) = %+v, %v", c, err)
	}

	if _, err = Load(filepath.Join(dir, "missing.toml")); err == nil {
		t.Error("want an error for a missing file")
	}

	bad := write(t, dir, "bad.toml", `timeout = "7s`)
	if _, err = Load(bad); err == nil || !strings.Contains(err.Error(), "bad.toml:") {
		t.Errorf("Load(bad) error = %v, want one naming bad.toml with a position", err)
	}
}

// TestOpen checks that Open combines Find and Load and reports the path used.
func TestOpen(t *testing.T) {
	dir := t.TempDir()
	p := write(t, dir, "c.toml", `public_ip_lookup = false`)
	l := Locator{Getenv: env(nil), System: filepath.Join(dir, "none")}

	c, path, err := l.Open(p)
	if err != nil || path != p || c.PublicIPLookup {
		t.Errorf("Open(file) = %+v, %q, %v", c, path, err)
	}
	c, path, err = l.Open("")
	if err != nil || path != "" || !c.PublicIPLookup {
		t.Errorf("Open(none) = %+v, %q, %v; want defaults", c, path, err)
	}
	if _, _, err = l.Open(filepath.Join(dir, "missing")); err == nil {
		t.Error("want an error for a missing explicit path")
	}
	bad := write(t, dir, "bad.toml", "nope = 1")
	if _, _, err = l.Open(bad); err == nil {
		t.Error("want an error for an invalid file")
	}
}

// TestWriteDefault checks the file written by `config init`: it must be the
// defaults byte for byte, load cleanly, and never overwrite anything.
func TestWriteDefault(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "deep", "er", "config.toml")

	if err := WriteDefault(p); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p)
	if err != nil || string(got) != DefaultTOML() {
		t.Fatalf("written file differs from the defaults (err=%v)", err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatalf("written file does not load: %v", err)
	}
	if want := Default(); len(c.Databases) != len(want.Databases) || c.Timeout != want.Timeout {
		t.Error("a written default file does not match the built-in defaults")
	}

	// Second run must refuse and leave the file alone.
	if err := os.WriteFile(p, []byte("mine = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err = WriteDefault(p)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("second WriteDefault error = %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "mine = 1\n" {
		t.Error("existing file was modified")
	}

	// A path that cannot be created is an error, not a panic.
	if err := WriteDefault(filepath.Join(p, "sub", "c.toml")); err == nil {
		t.Error("want an error when a parent is a regular file")
	}
	if err := WriteDefault(dir); err == nil {
		t.Error("want an error when the target is a directory")
	}
}

// TestDefaultLocator checks that the real locator reads the process
// environment and the system path constant.
func TestDefaultLocator(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/xdg-test")
	l := DefaultLocator()
	if got := l.UserPath(); got != "/xdg-test/checkip/config.toml" {
		t.Errorf("UserPath() = %q", got)
	}
	if l.System != SystemPath {
		t.Errorf("System = %q, want %q", l.System, SystemPath)
	}
}

// TestDataDir checks the override and the XDG data directory rules.
func TestDataDir(t *testing.T) {
	cases := []struct {
		name     string
		override string
		env      map[string]string
		want     string
	}{
		{"override wins", "/data", map[string]string{"XDG_DATA_HOME": "/x", "HOME": "/h"}, "/data"},
		{"xdg", "", map[string]string{"XDG_DATA_HOME": "/x", "HOME": "/h"}, "/x/checkip"},
		{"home", "", map[string]string{"HOME": "/h"}, "/h/.local/share/checkip"},
		{"relative xdg ignored", "", map[string]string{"XDG_DATA_HOME": "x", "HOME": "/h"}, "/h/.local/share/checkip"},
		{"relative home", "", map[string]string{"HOME": "h"}, ""},
		{"nothing", "", nil, ""},
	}
	for _, tc := range cases {
		l := Locator{Getenv: env(tc.env)}
		if got := l.DataDir(tc.override); got != tc.want {
			t.Errorf("%s: DataDir(%q) = %q, want %q", tc.name, tc.override, got, tc.want)
		}
	}
}
