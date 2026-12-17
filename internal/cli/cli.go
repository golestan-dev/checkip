// Package cli parses checkip's command line and merges it with the config.
//
// Parse turns the arguments into an Invocation. Nothing is read from disk
// there, so a bad command line fails fast. Invocation.Config then loads the
// config file and applies the flags the user actually typed, which gives the
// precedence: flags beat the config file, which beats the built-in defaults.
package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/pflag"

	"github.com/golestan-dev/checkip/internal/config"
	"github.com/golestan-dev/checkip/pkg/target"
)

// Subcommands. A subcommand is only recognised as the very first argument,
// so `checkip -4 update` looks up a host called "update" and so does
// `checkip -- update`.
const (
	CmdLookup = ""       // the default: look up the addresses in Args
	CmdUpdate = "update" // refresh databases; Args names which ones
	CmdConfig = "config" // path | init | check; Args holds the word
)

// helpText is the --help output. It is written by hand because pflag's
// generated listing is cluttered with "[=true|false]" on every switch; a test
// checks that every flag declared in newFlagSet is mentioned here.
const helpText = `usage: checkip [flags] [ip|hostname|-]...
       checkip update [flags] [name]...
       checkip config [flags] path|init|check

With no address, show this machine's local and public IP. An address of -
reads addresses from standard input. Every flag except -4, -6, -h and -V
also has a key in the config file.

lookup flags:
  -4, --ipv4                 only IPv4 addresses
  -6, --ipv6                 only IPv6 addresses

output flags:
      --format NAME          pretty (default), json or short
  -j, --json                 same as --format json
      --short TEMPLATE       one line per address, e.g. '{ip} {country}'
                             (implies --format short)
      --color WHEN           auto, always or never
      --missing TEXT         shown for a field with no data

config flags:
  -c, --config PATH          config file (default: $CHECKIP_CONFIG, then
                             ~/.config/checkip/config.toml, then
                             /etc/checkip.toml)
      --timeout DURATION     network timeout, e.g. 3s
      --stale-after DURATION warn when a database is older, e.g. 45d; 0 = never
      --public-ip-lookup=false
                             do not look up the public IP
      --no-public-ip-lookup  same as --public-ip-lookup=false
      --ip-endpoint URL      public IP endpoint; repeat for several; replaces
                             the configured list
      --db NAME=URL          database location; repeat for several; keeps the
                             configured fields of an existing NAME
      --data-dir DIR         where downloaded databases are kept

  -V, --version              print the version
  -h, --help                 print this help
`

// HelpText returns the full --help output.
func HelpText() string { return helpText }

// Invocation is a parsed command line.
type Invocation struct {
	Command string        // CmdLookup, CmdUpdate or CmdConfig
	Args    []string      // positional arguments after the subcommand
	Family  target.Family // -4 / -6 filter; target.Any when neither is given
	Help    bool          // -h: print the help text and stop
	Version bool          // -V: print the version and stop

	ConfigPath string // -c; empty means "search the usual places"
	DataDir    string // --data-dir; empty means the default location

	fs   *pflag.FlagSet
	vals flagValues
	dbs  []dbOverride // --db NAME=URL, already split
	dur  struct{ timeout, staleAfter config.Duration }
}

// flagValues holds the raw values pflag writes into. Only flags that the user
// actually typed (fs.Changed) are applied to the config.
type flagValues struct {
	v4, v6, json, help, version bool
	publicLookup, noPublicLook  bool
	timeout, staleAfter         string
	color, format, short        string
	missing                     string
	endpoints, dbs              []string
}

// dbOverride is one --db NAME=URL.
type dbOverride struct{ name, url string }

// newFlagSet declares every flag. The order here is the order of --help.
func (inv *Invocation) newFlagSet() *pflag.FlagSet {
	v := &inv.vals
	fs := pflag.NewFlagSet("checkip", pflag.ContinueOnError)
	fs.SetOutput(io.Discard) // errors are returned and printed by the caller
	fs.SortFlags = false

	fs.BoolVarP(&v.v4, "ipv4", "4", false, "only IPv4 addresses")
	fs.BoolVarP(&v.v6, "ipv6", "6", false, "only IPv6 addresses")
	fs.StringVarP(&inv.ConfigPath, "config", "c", "", "read config from `PATH` (default: $"+config.EnvVar+", ~/.config/checkip/config.toml, /etc/checkip.toml)")

	fs.StringVar(&v.format, "format", "", "output format: pretty, json or short")
	fs.BoolVarP(&v.json, "json", "j", false, "same as --format json")
	fs.StringVar(&v.short, "short", "", "output one line per address using `TEMPLATE`, e.g. '{ip} {country}' (implies --format short)")
	fs.StringVar(&v.color, "color", "", "color output: auto, always or never")
	fs.StringVar(&v.missing, "missing", "", "show `TEXT` for a field with no data")

	fs.StringVar(&v.timeout, "timeout", "", "network timeout, e.g. 3s")
	fs.StringVar(&v.staleAfter, "stale-after", "", "warn when a database is older than this, e.g. 45d; 0 disables")
	fs.BoolVar(&v.publicLookup, "public-ip-lookup", true, "look up the public IP; use --public-ip-lookup=false to turn it off")
	fs.BoolVar(&v.noPublicLook, "no-public-ip-lookup", false, "same as --public-ip-lookup=false")
	fs.StringArrayVar(&v.endpoints, "ip-endpoint", nil, "public IP endpoint `URL`; repeat for several; replaces the configured list")
	fs.StringArrayVar(&v.dbs, "db", nil, "set a database URL as `NAME=URL`; repeatable; keeps the configured fields")
	fs.StringVar(&inv.DataDir, "data-dir", "", "keep downloaded databases in `DIR`")

	fs.BoolVarP(&v.version, "version", "V", false, "print the version and exit")
	fs.BoolVarP(&v.help, "help", "h", false, "print this help and exit")
	return fs
}

// Parse reads a command line (without the program name). It checks that the
// flags are well formed and consistent with each other, but does not touch
// the config file; see Invocation.Config for that.
func Parse(args []string) (*Invocation, error) {
	inv := &Invocation{}
	if len(args) > 0 && (args[0] == CmdUpdate || args[0] == CmdConfig) {
		inv.Command, args = args[0], args[1:]
	}

	inv.fs = inv.newFlagSet()
	if err := inv.fs.Parse(args); err != nil {
		return nil, err // pflag words these well: "unknown flag: --x"
	}
	inv.Args = inv.fs.Args()
	v := &inv.vals
	inv.Help, inv.Version = v.help, v.version

	// -h and -V win over everything else, including mistakes elsewhere.
	if inv.Help || inv.Version {
		return inv, nil
	}
	if err := inv.check(); err != nil {
		return nil, err
	}
	return inv, nil
}

// check validates flag combinations and pre-parses the values that need it.
func (inv *Invocation) check() error {
	v := &inv.vals
	fs := inv.fs

	switch {
	case v.v4 && v.v6:
		return errors.New("-4 and -6 cannot be combined")
	case v.v4:
		inv.Family = target.V4
	case v.v6:
		inv.Family = target.V6
	}

	if v.json && fs.Changed("format") && v.format != "json" {
		return fmt.Errorf("-j conflicts with --format %s", v.format)
	}
	if fs.Changed("public-ip-lookup") && fs.Changed("no-public-ip-lookup") && v.publicLookup {
		return errors.New("--public-ip-lookup and --no-public-ip-lookup contradict each other")
	}

	if fs.Changed("timeout") {
		if err := inv.dur.timeout.UnmarshalText([]byte(v.timeout)); err != nil {
			return fmt.Errorf("--timeout: %w", err)
		}
	}
	if fs.Changed("stale-after") {
		if err := inv.dur.staleAfter.UnmarshalText([]byte(v.staleAfter)); err != nil {
			return fmt.Errorf("--stale-after: %w", err)
		}
	}

	for _, s := range v.dbs {
		name, url, ok := strings.Cut(s, "=")
		if !ok || name == "" || url == "" {
			return fmt.Errorf("--db %q: want NAME=URL", s)
		}
		inv.dbs = append(inv.dbs, dbOverride{name, url})
	}
	return nil
}

// Config loads the config file (found through l, or at ConfigPath) and
// applies the flags that were typed on top of it. The result is validated.
// path is the file used, or "" for the built-in defaults.
func (inv *Invocation) Config(l config.Locator) (cfg *config.Config, path string, err error) {
	cfg, path, err = l.Open(inv.ConfigPath)
	if err != nil {
		return nil, "", err
	}
	inv.apply(cfg)
	if err := cfg.Validate(); err != nil {
		return nil, "", err
	}
	return cfg, path, nil
}

// apply copies every flag the user typed onto cfg. Flags left alone change
// nothing, so the config file (or default) value stays.
func (inv *Invocation) apply(cfg *config.Config) {
	v, fs := &inv.vals, inv.fs

	if fs.Changed("timeout") {
		cfg.Timeout = inv.dur.timeout
	}
	if fs.Changed("stale-after") {
		cfg.StaleAfter = inv.dur.staleAfter
	}
	if fs.Changed("public-ip-lookup") {
		cfg.PublicIPLookup = v.publicLookup
	}
	if fs.Changed("no-public-ip-lookup") && v.noPublicLook {
		cfg.PublicIPLookup = false
	}
	if fs.Changed("ip-endpoint") {
		cfg.IPEndpoints = append([]string(nil), v.endpoints...)
	}

	if fs.Changed("color") {
		cfg.Output.Color = v.color
	}
	if fs.Changed("missing") {
		cfg.Output.Missing = v.missing
	}
	if fs.Changed("short") {
		cfg.Output.Short = v.short
		cfg.Output.Format = "short" // --short implies it; --format/-j below can still override
	}
	if fs.Changed("format") {
		cfg.Output.Format = v.format
	}
	if v.json {
		cfg.Output.Format = "json"
	}

	for _, o := range inv.dbs {
		setDatabaseURL(cfg, o.name, o.url)
	}
}

// setDatabaseURL points database name at url. An existing entry keeps its
// configured fields; an unknown name is added with none, which shows the whole
// record.
func setDatabaseURL(cfg *config.Config, name, url string) {
	for i := range cfg.Databases {
		if cfg.Databases[i].Name == name {
			cfg.Databases[i].URL = url
			return
		}
	}
	cfg.Databases = append(cfg.Databases, config.Database{Name: name, URL: url})
}
