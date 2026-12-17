// discover.go finds the configuration file and reads or creates it on disk.
//
// Search order, first match wins:
//
//  1. the explicit path (the -c flag)
//  2. $CHECKIP_CONFIG
//  3. $XDG_CONFIG_HOME/checkip/config.toml (default ~/.config/checkip/config.toml)
//  4. /etc/checkip.toml
//
// An explicit path that does not exist is an error. When nothing is found the
// caller uses the built-in defaults, so checkip works with no file at all.

package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// EnvVar names the environment variable that points at a config file.
const EnvVar = "CHECKIP_CONFIG"

// SystemPath is the system-wide config file, used when the user has none.
const SystemPath = "/etc/checkip.toml"

// Locator finds config files. The environment and the system path are fields
// so tests can point them at a temporary directory.
type Locator struct {
	Getenv func(string) string // normally os.Getenv
	System string              // normally SystemPath
}

// DefaultLocator returns a Locator for the real environment.
func DefaultLocator() Locator {
	return Locator{Getenv: os.Getenv, System: SystemPath}
}

// UserPath returns the per-user config file location, following the XDG base
// directory rules: $XDG_CONFIG_HOME when it is an absolute path, otherwise
// $HOME/.config. It returns "" when neither is usable.
func (l Locator) UserPath() string {
	if dir := l.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "checkip", "config.toml")
	}
	if home := l.Getenv("HOME"); filepath.IsAbs(home) {
		return filepath.Join(home, ".config", "checkip", "config.toml")
	}
	return ""
}

// DataDir returns the directory for downloaded databases: override (the
// --data-dir flag) if set, else $XDG_DATA_HOME/checkip, else
// $HOME/.local/share/checkip. It returns "" when none of them is usable.
func (l Locator) DataDir(override string) string {
	if override != "" {
		return override
	}
	if dir := l.Getenv("XDG_DATA_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "checkip")
	}
	if home := l.Getenv("HOME"); filepath.IsAbs(home) {
		return filepath.Join(home, ".local", "share", "checkip")
	}
	return ""
}

// Find returns the config file to use, or "" when there is none and the
// built-in defaults apply. explicit is the -c flag value, or "".
func (l Locator) Find(explicit string) (string, error) {
	if explicit == "" {
		explicit = l.Getenv(EnvVar)
	}
	if explicit != "" {
		if err := mustBeFile(explicit); err != nil {
			return "", err
		}
		return explicit, nil
	}

	for _, p := range []string{l.UserPath(), l.System} {
		if p == "" {
			continue
		}
		switch err := mustBeFile(p); {
		case err == nil:
			return p, nil
		case errors.Is(err, fs.ErrNotExist):
			continue // not there; try the next location
		default:
			return "", err // exists but unusable: say so instead of skipping it
		}
	}
	return "", nil
}

// mustBeFile returns an error unless p is an existing regular file (or a
// symlink to one).
func mustBeFile(p string) error {
	fi, err := os.Stat(p)
	if err != nil {
		return err // the *PathError already names the path
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s: not a regular file", p)
	}
	return nil
}

// Load reads and validates the config file at path on top of the defaults.
// An empty path returns the built-in defaults.
func Load(path string) (*Config, error) {
	if path == "" {
		return Default(), nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data, path)
}

// Open finds the config file with l.Find and loads it. The returned path is
// "" when the built-in defaults are in use.
func (l Locator) Open(explicit string) (cfg *Config, path string, err error) {
	path, err = l.Find(explicit)
	if err != nil {
		return nil, "", err
	}
	cfg, err = Load(path)
	if err != nil {
		return nil, "", err
	}
	return cfg, path, nil
}

// WriteDefault creates a config file at path containing the built-in defaults,
// making parent directories as needed. It never overwrites: an existing file,
// even an empty one, is an error.
func WriteDefault(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%s already exists; not overwriting it", path)
		}
		return err
	}
	if _, err := f.WriteString(defaultTOML); err != nil {
		f.Close()
		os.Remove(path) // do not leave a truncated file behind
		return err
	}
	return f.Close()
}
