// Command checkip looks up IP addresses in local MMDB databases.
package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"time"

	"github.com/golestan-dev/checkip/internal/app"
	"github.com/golestan-dev/checkip/internal/cli"
	"github.com/golestan-dev/checkip/internal/config"
	"github.com/golestan-dev/checkip/pkg/localip"
	"github.com/golestan-dev/checkip/pkg/publicip"
	"github.com/golestan-dev/checkip/pkg/target"
)

// version is set at build time: -ldflags "-X main.version=v1.2.3".
var version = "dev"

// locator finds the config file. It is a variable so tests can aim it at a
// temporary directory instead of the real environment.
var locator = config.DefaultLocator()

// Process-wide inputs that tests replace: standard input, the DNS resolver
// used for hostnames, the clock used for the stale-database warning, the
// dialer that finds this machine's local address, and the public IP lookup.
var (
	stdin    io.Reader        = os.Stdin
	resolver target.Resolver  = net.DefaultResolver
	now      func() time.Time = time.Now
	dial     localip.Dialer   = net.Dial
	public   app.PublicFunc   = publicip.Find
)

// main runs the program and exits with its status code.
func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is the whole program with its I/O passed in, so tests can drive it.
// It returns the process exit code.
func run(args []string, stdout, stderr io.Writer) int {
	inv, err := cli.Parse(args)
	if err != nil {
		fmt.Fprintf(stderr, "checkip: %v\ntry 'checkip --help'\n", err)
		return 2
	}
	switch {
	case inv.Help:
		fmt.Fprint(stdout, cli.HelpText())
		return 0
	case inv.Version:
		fmt.Fprintf(stdout, "checkip %s\n", version)
		return 0
	case inv.Command == cli.CmdConfig:
		return runConfig(inv, stdout, stderr)
	default: // cli.CmdLookup or cli.CmdUpdate
		// Ctrl-C cancels pending lookups and downloads instead of waiting.
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		env := app.Env{
			Stdin:     stdin,
			Stdout:    stdout,
			Stderr:    stderr,
			Locator:   locator,
			Resolver:  resolver,
			Dial:      dial,
			Public:    public,
			UserAgent: "checkip/" + version,
			IsTTY:     isTerminal(stdout),
			NoColor:   os.Getenv("NO_COLOR") != "",
			Now:       now,
		}
		if inv.Command == cli.CmdUpdate {
			return app.Update(ctx, inv, env)
		}
		return app.Lookup(ctx, inv, env)
	}
}

// configUsage is printed for a bad `checkip config` command line.
const configUsage = "usage: checkip config path|init|check"

// runConfig implements `checkip config path|init|check`:
//
//	path   print the config file in use, or "(built-in defaults)"
//	init   write the default config to the per-user location, or to -c PATH
//	check  load and validate the config with any flags applied, then report
//	       where it came from
func runConfig(inv *cli.Invocation, stdout, stderr io.Writer) int {
	if len(inv.Args) != 1 {
		fmt.Fprintln(stderr, configUsage)
		return 2
	}

	switch inv.Args[0] {
	case "path":
		p, err := locator.Find(inv.ConfigPath)
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintln(stdout, describe(p))

	case "check":
		_, p, err := inv.Config(locator)
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "ok: %s\n", describe(p))

	case "init":
		p := inv.ConfigPath
		if p == "" {
			p = locator.UserPath()
		}
		if p == "" {
			return fail(stderr, fmt.Errorf("cannot tell where to write: neither XDG_CONFIG_HOME nor HOME is set to an absolute path"))
		}
		if err := config.WriteDefault(p); err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "wrote %s\n", p)

	default:
		fmt.Fprintf(stderr, "checkip: unknown config command %q\n%s\n", inv.Args[0], configUsage)
		return 2
	}
	return 0
}

// isTerminal reports whether w is a terminal. Anything that is not a plain
// *os.File (a pipe, a test buffer) is not one.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// describe names a config source for display; "" means the built-in defaults.
func describe(path string) string {
	if path == "" {
		return "(built-in defaults)"
	}
	return path
}

// fail prints err as "checkip: ..." on stderr and returns the exit code for
// usage and runtime errors.
func fail(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "checkip: %v\n", err)
	return 2
}
