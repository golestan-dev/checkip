// Command checkip looks up IP addresses in local MMDB databases.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/golestan-dev/checkip/internal/config"
)

// version is set at build time: -ldflags "-X main.version=v1.2.3".
var version = "dev"

// locator finds the config file. It is a variable so tests can aim it at a
// temporary directory instead of the real environment.
var locator = config.DefaultLocator()

// main runs the program and exits with its status code.
func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is the whole program with its I/O passed in, so tests can drive it.
// It returns the process exit code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "--version" || args[0] == "-V") {
		fmt.Fprintf(stdout, "checkip %s\n", version)
		return 0
	}
	if len(args) > 0 && args[0] == "config" {
		return runConfig(args[1:], stdout, stderr)
	}

	fmt.Fprintln(stderr, "checkip: not implemented yet (try --version)")
	return 2
}

// configUsage is printed for a bad `checkip config` command line.
const configUsage = "usage: checkip config path|init|check"

// runConfig implements `checkip config path|init|check`:
//
//	path   print the config file in use, or "(built-in defaults)"
//	init   write the default config to the per-user location
//	check  load and validate the config, then report where it came from
//
// The config file comes from $CHECKIP_CONFIG or the usual locations; the -c
// flag is wired in with the rest of the flags later.
func runConfig(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, configUsage)
		return 2
	}

	switch args[0] {
	case "path":
		p, err := locator.Find("")
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintln(stdout, describe(p))

	case "check":
		_, p, err := locator.Open("")
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "ok: %s\n", describe(p))

	case "init":
		p := locator.UserPath()
		if p == "" {
			return fail(stderr, fmt.Errorf("cannot tell where to write: neither XDG_CONFIG_HOME nor HOME is set to an absolute path"))
		}
		if err := config.WriteDefault(p); err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "wrote %s\n", p)

	default:
		fmt.Fprintf(stderr, "checkip: unknown config command %q\n%s\n", args[0], configUsage)
		return 2
	}
	return 0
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
