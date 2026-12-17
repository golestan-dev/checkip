// cli_test.go tests command-line parsing and the flag > config > default
// precedence.

package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"

	"github.com/golestan-dev/checkip/internal/config"
	"github.com/golestan-dev/checkip/pkg/target"
)

// parse is Parse that fails the test on error.
func parse(t *testing.T, args ...string) *Invocation {
	t.Helper()
	inv, err := Parse(args)
	if err != nil {
		t.Fatalf("Parse(%q): %v", args, err)
	}
	return inv
}

// TestParseShape checks commands, positional arguments and the family filter.
func TestParseShape(t *testing.T) {
	cases := []struct {
		args    []string
		command string
		rest    []string
		family  target.Family
	}{
		{nil, CmdLookup, nil, target.Any},
		{[]string{"1.1.1.1", "example.org"}, CmdLookup, []string{"1.1.1.1", "example.org"}, target.Any},
		{[]string{"-4", "1.1.1.1"}, CmdLookup, []string{"1.1.1.1"}, target.V4},
		{[]string{"1.1.1.1", "-6"}, CmdLookup, []string{"1.1.1.1"}, target.V6}, // flags may follow arguments
		{[]string{"-"}, CmdLookup, []string{"-"}, target.Any},
		{[]string{"--", "-4"}, CmdLookup, []string{"-4"}, target.Any}, // after -- everything is an argument
		{[]string{"update"}, CmdUpdate, nil, target.Any},
		{[]string{"update", "asn", "country"}, CmdUpdate, []string{"asn", "country"}, target.Any},
		{[]string{"update", "--timeout", "1s", "asn"}, CmdUpdate, []string{"asn"}, target.Any},
		{[]string{"config", "path"}, CmdConfig, []string{"path"}, target.Any},
		{[]string{"config", "-c", "/x", "check"}, CmdConfig, []string{"check"}, target.Any},
		// A subcommand word is only special as the first argument.
		{[]string{"-4", "update"}, CmdLookup, []string{"update"}, target.V4},
		{[]string{"--", "update"}, CmdLookup, []string{"update"}, target.Any},
		{[]string{"1.1.1.1", "config"}, CmdLookup, []string{"1.1.1.1", "config"}, target.Any},
	}
	for _, tc := range cases {
		inv := parse(t, tc.args...)
		if inv.Command != tc.command || !(len(inv.Args) == 0 && len(tc.rest) == 0 || reflect.DeepEqual(inv.Args, tc.rest)) || inv.Family != tc.family {
			t.Errorf("Parse(%q) = {%q %q %v}, want {%q %q %v}", tc.args, inv.Command, inv.Args, inv.Family, tc.command, tc.rest, tc.family)
		}
	}
}

// TestParseSimpleFlags checks the flags that only set a field on Invocation.
func TestParseSimpleFlags(t *testing.T) {
	inv := parse(t, "-c", "/etc/x.toml", "--data-dir", "/var/db", "1.1.1.1")
	if inv.ConfigPath != "/etc/x.toml" || inv.DataDir != "/var/db" {
		t.Errorf("ConfigPath=%q DataDir=%q", inv.ConfigPath, inv.DataDir)
	}
	inv = parse(t, "--config=/y.toml")
	if inv.ConfigPath != "/y.toml" {
		t.Errorf("ConfigPath = %q", inv.ConfigPath)
	}
	for _, f := range []string{"-h", "--help"} {
		if inv := parse(t, f); !inv.Help || inv.Version {
			t.Errorf("%s: Help=%v Version=%v", f, inv.Help, inv.Version)
		}
	}
	for _, f := range []string{"-V", "--version"} {
		if inv := parse(t, f); !inv.Version || inv.Help {
			t.Errorf("%s: Help=%v Version=%v", f, inv.Help, inv.Version)
		}
	}
}

// TestHelpWinsOverMistakes checks that -h/-V work even next to a bad value.
func TestHelpWinsOverMistakes(t *testing.T) {
	inv := parse(t, "-4", "-6", "--timeout", "bogus", "--help")
	if !inv.Help {
		t.Error("--help was not honoured")
	}
}

// TestParseErrors checks every rejected command line.
func TestParseErrors(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--nope"}, "unknown flag: --nope"},
		{[]string{"-x"}, "unknown shorthand flag"},
		{[]string{"-c"}, "flag needs an argument"},
		{[]string{"--timeout"}, "flag needs an argument"},
		{[]string{"-4", "-6"}, "-4 and -6 cannot be combined"},
		{[]string{"-j", "--format", "short"}, "-j conflicts with --format short"},
		{[]string{"--public-ip-lookup", "--no-public-ip-lookup"}, "contradict"},
		{[]string{"--timeout", "soon"}, "--timeout: invalid duration"},
		{[]string{"--timeout", "-3s"}, "--timeout:"},
		{[]string{"--stale-after", "1w"}, "--stale-after: invalid duration"},
		{[]string{"--db", "asn"}, `--db "asn": want NAME=URL`},
		{[]string{"--db", "=http://x"}, "want NAME=URL"},
		{[]string{"--db", "asn="}, "want NAME=URL"},
		{[]string{"--db=a=b=c", "--db", "x"}, "want NAME=URL"}, // the second is bad
	}
	for _, tc := range cases {
		inv, err := Parse(tc.args)
		if err == nil {
			t.Errorf("Parse(%q) = %+v, want error containing %q", tc.args, inv, tc.want)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Parse(%q) error = %q, want it to contain %q", tc.args, err, tc.want)
		}
	}
}

// TestParseAcceptsLegalCombos covers combinations that look suspicious but
// are allowed.
func TestParseAcceptsLegalCombos(t *testing.T) {
	for _, args := range [][]string{
		{"-j", "--format", "json"},
		{"--public-ip-lookup=false", "--no-public-ip-lookup"},
		{"--public-ip-lookup=false"},
		{"--db", "x=file:///a.mmdb", "--db", "y=https://h/b.mmdb?a=b"}, // '=' inside the URL
		{"--stale-after", "0"},
	} {
		parse(t, args...)
	}
}

// loc returns a Locator whose only config file is a new file holding content,
// and that file's path. With content == "" it uses no file at all.
func loc(t *testing.T, content string) (config.Locator, string) {
	t.Helper()
	dir := t.TempDir()
	l := config.Locator{Getenv: func(string) string { return "" }, System: filepath.Join(dir, "none")}
	if content == "" {
		return l, ""
	}
	p := filepath.Join(dir, "c.toml")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return l, p
}

// load parses args, then builds the merged config with a config file of the
// given content.
func load(t *testing.T, content string, args ...string) *config.Config {
	t.Helper()
	l, p := loc(t, content)
	if p != "" {
		args = append([]string{"-c", p}, args...)
	}
	cfg, _, err := parse(t, args...).Config(l)
	if err != nil {
		t.Fatalf("Config(%q): %v", args, err)
	}
	return cfg
}

// TestNoFlagsLeavesConfigAlone checks that untouched flags change nothing:
// with no flags the result is exactly the file's (or default) config.
func TestNoFlagsLeavesConfigAlone(t *testing.T) {
	if got, want := load(t, ""), config.Default(); !reflect.DeepEqual(got, want) {
		t.Errorf("defaults changed by no flags:\n got %+v\nwant %+v", got, want)
	}
	cfg := load(t, "timeout = \"9s\"\npublic_ip_lookup = false\n[output]\nformat = \"json\"\ncolor = \"never\"\n")
	if cfg.Timeout.Std() != 9*time.Second || cfg.PublicIPLookup || cfg.Output.Format != "json" || cfg.Output.Color != "never" {
		t.Errorf("file values were overridden by absent flags: %+v", cfg)
	}
}

// TestFlagsBeatFileAndDefaults checks that each flag wins over the config.
func TestFlagsBeatFileAndDefaults(t *testing.T) {
	file := "timeout = \"9s\"\nstale_after = \"1d\"\n[output]\ncolor = \"never\"\nmissing = \"n/a\"\nformat = \"json\"\n"
	cfg := load(t, file,
		"--timeout", "2s", "--stale-after", "0", "--color", "always", "--missing", "?",
		"--format", "short", "--ip-endpoint", "http://a/ip", "--ip-endpoint", "https://b/ip",
		"--public-ip-lookup=false")
	if cfg.Timeout.Std() != 2*time.Second || cfg.StaleAfter != 0 {
		t.Errorf("durations: timeout=%v stale=%v", cfg.Timeout, cfg.StaleAfter)
	}
	if cfg.Output.Color != "always" || cfg.Output.Missing != "?" || cfg.Output.Format != "short" {
		t.Errorf("output: %+v", cfg.Output)
	}
	if want := []string{"http://a/ip", "https://b/ip"}; !reflect.DeepEqual(cfg.IPEndpoints, want) {
		t.Errorf("endpoints = %v, want %v", cfg.IPEndpoints, want)
	}
	if cfg.PublicIPLookup {
		t.Error("--public-ip-lookup=false was ignored")
	}

	// The same flags over the defaults, with no file.
	cfg = load(t, "", "--timeout", "2s")
	if cfg.Timeout.Std() != 2*time.Second || cfg.StaleAfter == 0 {
		t.Errorf("timeout=%v stale=%v", cfg.Timeout, cfg.StaleAfter)
	}
}

// TestPublicLookupFlags covers both ways to switch the lookup, and turning it
// back on over a file that disabled it.
func TestPublicLookupFlags(t *testing.T) {
	off := "public_ip_lookup = false\n"
	if load(t, "", "--no-public-ip-lookup").PublicIPLookup {
		t.Error("--no-public-ip-lookup did not disable the lookup")
	}
	if !load(t, off, "--public-ip-lookup").PublicIPLookup {
		t.Error("--public-ip-lookup did not re-enable the lookup")
	}
	if load(t, off).PublicIPLookup {
		t.Error("file setting lost")
	}
	if !load(t, "", "--no-public-ip-lookup=false").PublicIPLookup {
		t.Error("--no-public-ip-lookup=false should change nothing")
	}
}

// TestFormatFlags checks how --short, --format and -j combine.
func TestFormatFlags(t *testing.T) {
	cases := []struct {
		args       []string
		wantFormat string
		wantShort  string
	}{
		{nil, "pretty", "{ip} {asn} {organization} {country}"},
		{[]string{"-j"}, "json", "{ip} {asn} {organization} {country}"},
		{[]string{"--short", "{ip} {country}"}, "short", "{ip} {country}"},
		{[]string{"--short", "{ip}", "--format", "pretty"}, "pretty", "{ip}"}, // explicit --format wins
		{[]string{"--short", "{ip}", "-j"}, "json", "{ip}"},
		{[]string{"--format", "json", "--short", "{ip}"}, "json", "{ip}"}, // order does not matter
	}
	for _, tc := range cases {
		cfg := load(t, "", tc.args...)
		if cfg.Output.Format != tc.wantFormat || cfg.Output.Short != tc.wantShort {
			t.Errorf("%q: format=%q short=%q; want %q, %q", tc.args, cfg.Output.Format, cfg.Output.Short, tc.wantFormat, tc.wantShort)
		}
	}
}

// TestDBFlag checks --db: replace the URL and keep fields, add a new entry
// with no fields, and last one wins for a repeated name.
func TestDBFlag(t *testing.T) {
	cfg := load(t, "", "--db", "asn=file:///srv/asn.mmdb", "--db", "city=https://h/city.mmdb?x=1")
	if len(cfg.Databases) != 3 {
		t.Fatalf("databases = %+v, want asn, country, city", cfg.Databases)
	}
	asn, country, city := cfg.Databases[0], cfg.Databases[1], cfg.Databases[2]
	if asn.URL != "file:///srv/asn.mmdb" || len(asn.Fields) != 2 || asn.Fields[0].Name != "asn" {
		t.Errorf("asn = %+v: URL should change and fields stay", asn)
	}
	if country.URL != config.Default().Databases[1].URL {
		t.Errorf("country was touched: %+v", country)
	}
	if city.Name != "city" || city.URL != "https://h/city.mmdb?x=1" || len(city.Fields) != 0 {
		t.Errorf("city = %+v, want a new entry with no fields", city)
	}

	cfg = load(t, "", "--db", "asn=file:///a", "--db", "asn=file:///b")
	if cfg.Databases[0].URL != "file:///b" || len(cfg.Databases) != 2 {
		t.Errorf("repeated name: %+v", cfg.Databases)
	}
}

// TestDBFlagDoesNotLeak checks the defaults are not changed by --db.
func TestDBFlagDoesNotLeak(t *testing.T) {
	load(t, "", "--db", "asn=file:///x")
	if config.Default().Databases[0].URL == "file:///x" {
		t.Error("--db modified the shared defaults")
	}
}

// TestConfigErrors checks that bad merged results are rejected, whether the
// fault comes from a flag or from the file.
func TestConfigErrors(t *testing.T) {
	cases := []struct {
		name, file string
		args       []string
		want       string
	}{
		{"zero timeout", "", []string{"--timeout", "0s"}, "timeout must be greater than 0"},
		{"bad color", "", []string{"--color", "sometimes"}, "output.color"},
		{"bad format", "", []string{"--format", "xml"}, "output.format"},
		{"bad template", "", []string{"--short", "{nope}"}, "unknown placeholder {nope}"},
		{"bad endpoint", "", []string{"--ip-endpoint", "ftp://x"}, "unsupported scheme"},
		{"no endpoints", "", []string{"--ip-endpoint="}, "ip_endpoints[0]"},
		{"bad db url", "", []string{"--db", "asn=ftp://x"}, "unsupported scheme"},
		{"bad db name", "", []string{"--db", "A/B=file:///x"}, "invalid name"},
		{"broken file", "timeout = ", nil, "c.toml:1:"},
		{"flag cannot fix file", "bogus = 1", []string{"--timeout", "1s"}, "unknown key"},
	}
	for _, tc := range cases {
		l, p := loc(t, tc.file)
		args := tc.args
		if p != "" {
			args = append([]string{"-c", p}, args...)
		}
		_, _, err := parse(t, args...).Config(l)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want it to contain %q", tc.name, err, tc.want)
		}
	}

	// A missing -c file is an error from the locator.
	l, _ := loc(t, "")
	if _, _, err := parse(t, "-c", "/nonexistent/x.toml").Config(l); err == nil {
		t.Error("want an error for a missing -c file")
	}
}

// TestConfigReportsPath checks the path returned alongside the config.
func TestConfigReportsPath(t *testing.T) {
	l, p := loc(t, "timeout = \"4s\"\n")
	_, got, err := parse(t, "-c", p).Config(l)
	if err != nil || got != p {
		t.Errorf("path = %q, %v; want %q", got, err, p)
	}
	_, got, err = parse(t).Config(l)
	if err != nil || got != "" {
		t.Errorf("path = %q, %v; want the defaults", got, err)
	}
}

// TestHelpMentionsEveryFlag keeps the hand-written help in step with the flags
// that newFlagSet declares.
func TestHelpMentionsEveryFlag(t *testing.T) {
	help := HelpText()
	inv := &Invocation{}
	inv.newFlagSet().VisitAll(func(f *pflag.Flag) {
		if !strings.Contains(help, "--"+f.Name) {
			t.Errorf("help does not mention --%s", f.Name)
		}
		if f.Shorthand != "" && !strings.Contains(help, "-"+f.Shorthand+",") {
			t.Errorf("help does not mention -%s", f.Shorthand)
		}
	})
	for _, line := range strings.Split(help, "\n") {
		if len(line) > 80 {
			t.Errorf("help line is wider than 80 columns: %q", line)
		}
	}
}
