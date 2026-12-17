// Command checkip looks up IP addresses in local MMDB databases.
package main

import (
	"fmt"
	"io"
	"os"
)

// version is set at build time: -ldflags "-X main.version=v1.2.3".
var version = "dev"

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

	fmt.Fprintln(stderr, "checkip: not implemented yet (try --version)")
	return 2
}
