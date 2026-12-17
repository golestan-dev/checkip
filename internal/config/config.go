// Package config reads and validates checkip's TOML configuration.
//
// The built-in defaults are the embedded default.toml, read by the same code
// that reads a user's file, so the two cannot drift apart. A user's file only
// needs the keys it wants to change. The one exception is [[database]]: a file
// that defines any replaces the default list as a whole.
package config

import (
	_ "embed" // for the //go:embed directive below
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"

	"github.com/golestan-dev/checkip/internal/render"
)

// defaultTOML is the built-in configuration, compiled into the binary.
//
//go:embed default.toml
var defaultTOML string

// DefaultTOML returns the text of the built-in defaults. It is also what
// `checkip config init` writes to disk.
func DefaultTOML() string { return defaultTOML }

// Config is the validated configuration.
type Config struct {
	Timeout        Duration // limit for each network request
	StaleAfter     Duration // warn when a database is older than this; 0 disables
	PublicIPLookup bool     // look up the public IP when run without an address
	IPEndpoints    []string // URLs tried in order for the public IP lookup
	Output         Output
	Databases      []Database

	// Source names the file this was read from, or is empty for the built-in
	// defaults. It is only used in messages.
	Source string
}

// Output holds the display settings.
type Output struct {
	Color   string // "auto", "always" or "never"
	Format  string // "pretty", "json" or "short"
	Short   string // template for the short format
	Missing string // shown in place of an unavailable value
}

// Database is one MMDB database to look addresses up in.
type Database struct {
	Name string // identifier; also the cache file name for remote databases
	URL  string // http(s):// to download, or file:/// to use in place

	// Fields lists the values to extract, in display order. It is empty when
	// the configuration gave none, which means "show the whole record".
	Fields []Field
}

// Field maps an output name to a dotted path inside a database record.
type Field struct {
	Name string // e.g. "country"
	Path string // e.g. "country.iso_code"
}

// LocalPath returns the file a file:// database points to. ok is false for a
// remote database, which checkip keeps in its own data directory instead.
func (d Database) LocalPath() (path string, ok bool) {
	u, err := url.Parse(d.URL)
	if err != nil || !strings.EqualFold(u.Scheme, "file") {
		return "", false
	}
	return u.Path, true
}

// rawConfig mirrors the TOML file for the decoder. It is decoded into a fresh
// value and only the keys the file really contains are copied onto the
// defaults (see apply), so a partial file never inherits stray values from
// the defaults' arrays.
type rawConfig struct {
	Timeout        Duration      `toml:"timeout"`
	StaleAfter     Duration      `toml:"stale_after"`
	PublicIPLookup bool          `toml:"public_ip_lookup"`
	IPEndpoints    []string      `toml:"ip_endpoints"`
	Output         rawOutput     `toml:"output"`
	Database       []rawDatabase `toml:"database"`
}

type rawOutput struct {
	Color   string `toml:"color"`
	Format  string `toml:"format"`
	Short   string `toml:"short"`
	Missing string `toml:"missing"`
}

type rawDatabase struct {
	Name   string            `toml:"name"`
	URL    string            `toml:"url"`
	Fields map[string]string `toml:"fields"` // a map loses file order; see databases()
}

// defaults parses default.toml once. The embedded file is checked by the
// tests, so a failure here is a programming error and panics.
var defaults = sync.OnceValue(func() *Config {
	cfg, err := parseOnto(&Config{}, []byte(defaultTOML), "default.toml")
	if err != nil {
		panic("config: built-in default.toml is invalid: " + err.Error())
	}
	cfg.Source = ""
	return cfg
})

// Default returns the built-in configuration. Each call returns a new copy.
func Default() *Config { return defaults().clone() }

// Parse reads TOML text on top of the built-in defaults and validates the
// result. name identifies the text in error messages, normally a file path.
func Parse(data []byte, name string) (*Config, error) {
	return parseOnto(Default(), data, name)
}

// parseOnto decodes data strictly, copies the keys it defines onto cfg, and
// validates the outcome.
func parseOnto(cfg *Config, data []byte, name string) (*Config, error) {
	var raw rawConfig
	md, err := toml.Decode(string(data), &raw)
	if err != nil {
		return nil, decodeError(name, err)
	}
	if keys := md.Undecoded(); len(keys) > 0 {
		errs := make([]error, len(keys))
		for i, k := range keys {
			errs[i] = fmt.Errorf("%s: unknown key %q", name, k.String())
		}
		return nil, errors.Join(errs...)
	}

	apply(cfg, &raw, md)
	cfg.Source = name

	if problems := cfg.problems(); len(problems) > 0 {
		errs := make([]error, len(problems))
		for i, p := range problems {
			errs[i] = fmt.Errorf("%s: %s", name, p)
		}
		return nil, errors.Join(errs...)
	}
	return cfg, nil
}

// decodeError turns a TOML decoder error into "name:line:col: message" when the
// position is known, and "name: message" otherwise.
func decodeError(name string, err error) error {
	var pe toml.ParseError
	if errors.As(err, &pe) {
		return fmt.Errorf("%s:%d:%d: %s", name, pe.Position.Line, pe.Position.Col, pe.Message)
	}
	return fmt.Errorf("%s: %s", name, strings.TrimPrefix(err.Error(), "toml: "))
}

// apply copies onto dst every key that the file actually defined. Keys that
// are absent keep dst's value, which is how a partial file inherits defaults.
func apply(dst *Config, raw *rawConfig, md toml.MetaData) {
	if md.IsDefined("timeout") {
		dst.Timeout = raw.Timeout
	}
	if md.IsDefined("stale_after") {
		dst.StaleAfter = raw.StaleAfter
	}
	if md.IsDefined("public_ip_lookup") {
		dst.PublicIPLookup = raw.PublicIPLookup
	}
	if md.IsDefined("ip_endpoints") {
		dst.IPEndpoints = raw.IPEndpoints
	}
	if md.IsDefined("output", "color") {
		dst.Output.Color = raw.Output.Color
	}
	if md.IsDefined("output", "format") {
		dst.Output.Format = raw.Output.Format
	}
	if md.IsDefined("output", "short") {
		dst.Output.Short = raw.Output.Short
	}
	if md.IsDefined("output", "missing") {
		dst.Output.Missing = raw.Output.Missing
	}
	if md.IsDefined("database") {
		dst.Databases = databases(raw.Database, md)
	}
}

// databases converts the decoded tables and restores the order of each
// `fields` table as written in the file. The decoder hands fields over as a
// map, which forgets the order, but md.Keys() lists every key in file order
// and repeats ["database"] once per [[database]] table.
func databases(raw []rawDatabase, md toml.MetaData) []Database {
	order := make([][]string, len(raw)) // field names per database, in file order
	idx := -1
	for _, k := range md.Keys() {
		switch {
		case len(k) == 1 && k[0] == "database":
			idx++
		case len(k) == 3 && k[0] == "database" && k[1] == "fields" && idx >= 0 && idx < len(order):
			order[idx] = append(order[idx], k[2])
		}
	}

	out := make([]Database, len(raw))
	for i, r := range raw {
		out[i] = Database{Name: r.Name, URL: r.URL}
		for _, name := range order[i] {
			out[i].Fields = append(out[i].Fields, Field{Name: name, Path: r.Fields[name]})
		}
	}
	return out
}

// clone returns a deep copy, so callers can change a Config freely without
// touching the cached defaults.
func (c *Config) clone() *Config {
	out := *c
	out.IPEndpoints = append([]string(nil), c.IPEndpoints...)
	out.Databases = make([]Database, len(c.Databases))
	for i, d := range c.Databases {
		d.Fields = append([]Field(nil), d.Fields...)
		out.Databases[i] = d
	}
	return &out
}

// Validate checks the configuration and returns every problem found, one per
// line, or nil when it is valid. Parse already validates; call this again
// after changing a Config by hand, for example when flags override the file.
func (c *Config) Validate() error {
	problems := c.problems()
	if len(problems) == 0 {
		return nil
	}
	errs := make([]error, len(problems))
	for i, p := range problems {
		errs[i] = errors.New(p)
	}
	return errors.Join(errs...)
}

// problems returns a message for each thing wrong with c.
func (c *Config) problems() []string {
	var p []string
	add := func(format string, args ...any) { p = append(p, fmt.Sprintf(format, args...)) }

	if c.Timeout <= 0 {
		add("timeout must be greater than 0")
	}
	if c.StaleAfter < 0 {
		add("stale_after must not be negative")
	}

	if c.PublicIPLookup && len(c.IPEndpoints) == 0 {
		add("public_ip_lookup is true but ip_endpoints is empty (add an endpoint, or set public_ip_lookup = false)")
	}
	for i, ep := range c.IPEndpoints {
		if err := checkEndpoint(ep); err != nil {
			add("ip_endpoints[%d] %q: %v", i, ep, err)
		}
	}

	fieldNames, anyWholeRecord := c.checkDatabases(add)
	c.checkOutput(add, fieldNames, anyWholeRecord)
	return p
}

// checkDatabases validates the [[database]] list. It returns the set of field
// names that are defined, and whether some database has no fields at all (in
// which case the full list of names is not known).
func (c *Config) checkDatabases(add func(string, ...any)) (fieldNames map[string]bool, anyWholeRecord bool) {
	fieldNames = map[string]bool{}
	owner := map[string]string{} // field name -> database that defined it
	seen := map[string]bool{}

	if len(c.Databases) == 0 {
		add("at least one [[database]] is required")
	}
	for i, d := range c.Databases {
		switch {
		case d.Name == "":
			add("database #%d: name is required", i+1)
			continue
		case !validDatabaseName(d.Name):
			add("database %q: invalid name (use lowercase letters, digits, '-' and '_', starting with a letter or digit, at most %d characters)", d.Name, maxNameLen)
			continue
		case seen[d.Name]:
			add("database %q: name is used more than once", d.Name)
			continue
		}
		seen[d.Name] = true

		if err := checkDatabaseURL(d.URL); err != nil {
			add("database %q: url %q: %v", d.Name, d.URL, err)
		}
		if len(d.Fields) == 0 {
			anyWholeRecord = true
		}
		for _, f := range d.Fields {
			switch {
			case !render.ValidName(f.Name):
				add("database %q: field %q: name must be lowercase letters, digits or '_', starting with a letter", d.Name, f.Name)
			case render.IsReserved(f.Name):
				add("database %q: field %q: name is reserved (ip, scope and source are built in)", d.Name, f.Name)
			case owner[f.Name] != "":
				add("database %q: field %q: already defined by database %q", d.Name, f.Name, owner[f.Name])
			default:
				owner[f.Name] = d.Name
				fieldNames[f.Name] = true
			}
			if !validPath(f.Path) {
				add("database %q: field %q: path %q must be dotted names such as \"country.iso_code\"", d.Name, f.Name, f.Path)
			}
		}
	}
	return fieldNames, anyWholeRecord
}

// checkOutput validates the [output] table. fieldNames are the placeholders a
// template may use besides the built-in ones; when anyWholeRecord is set the
// real names are not known, so unknown placeholders cannot be rejected.
func (c *Config) checkOutput(add func(string, ...any), fieldNames map[string]bool, anyWholeRecord bool) {
	switch c.Output.Color {
	case "auto", "always", "never":
	default:
		add("output.color: unknown value %q (want auto, always or never)", c.Output.Color)
	}
	if _, err := render.ParseFormat(c.Output.Format); err != nil {
		add("output.format: %v", err)
	}

	tpl, err := render.ParseTemplate(c.Output.Short)
	if err != nil {
		add("output.short: %v", err)
		return
	}
	if anyWholeRecord {
		return
	}
	for _, name := range tpl.Names() {
		if !render.IsReserved(name) && !fieldNames[name] {
			add("output.short: unknown placeholder {%s} (use ip, scope, source or a field defined under [[database]])", name)
		}
	}
}

// maxNameLen bounds database names, which become file names.
const maxNameLen = 32

// validDatabaseName reports whether s is safe to use as a file name and is
// easy to type: lowercase letters, digits, '-' and '_', not starting with a
// symbol. This also rules out path separators and "..".
func validDatabaseName(s string) bool {
	if s == "" || len(s) > maxNameLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !isAlnum && (i == 0 || (c != '-' && c != '_')) {
			return false
		}
	}
	return true
}

// validPath reports whether s is a dotted path with no empty segment.
func validPath(s string) bool {
	if s == "" {
		return false
	}
	for _, seg := range strings.Split(s, ".") {
		if seg == "" {
			return false
		}
	}
	return true
}

// checkEndpoint validates a public IP endpoint. Only the http and https
// schemes are implemented so far.
func checkEndpoint(s string) error {
	u, err := url.Parse(s)
	if err != nil {
		return errors.New("not a valid URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Host == "" {
			return errors.New("missing host")
		}
		return nil
	case "":
		return errors.New("missing scheme (want http:// or https://)")
	}
	return fmt.Errorf("unsupported scheme %q (want http or https)", u.Scheme)
}

// checkDatabaseURL validates a database location: http(s) to download, or
// file:/// with an absolute path to use in place.
func checkDatabaseURL(s string) error {
	u, err := url.Parse(s)
	if err != nil {
		return errors.New("not a valid URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Host == "" {
			return errors.New("missing host")
		}
		return nil
	case "file":
		if u.Host != "" && u.Host != "localhost" {
			return errors.New("a file URL has no host; write file:///absolute/path")
		}
		if !path.IsAbs(u.Path) {
			return errors.New("a file URL needs an absolute path, as in file:///absolute/path")
		}
		return nil
	case "":
		return errors.New("missing scheme (want http://, https:// or file://)")
	}
	return fmt.Errorf("unsupported scheme %q (want http, https or file)", u.Scheme)
}
