// main_test.go drives run() the way a user does: with an argument list,
// capturing what the program prints and its exit code.

package main

import (
	"bytes"
	"strings"
	"testing"
)

// runCapture calls run and returns its exit code with everything it wrote to
// stdout and stderr.
func runCapture(args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = run(args, &out, &errb)
	return code, out.String(), errb.String()
}

// TestVersion checks that --version and -V print the build version, exit 0
// and write nothing to stderr.
func TestVersion(t *testing.T) {
	for _, flag := range []string{"--version", "-V"} {
		code, out, errs := runCapture(flag)
		if code != 0 {
			t.Errorf("%s: exit code = %d, want 0", flag, code)
		}
		if want := "checkip " + version + "\n"; out != want {
			t.Errorf("%s: stdout = %q, want %q", flag, out, want)
		}
		if errs != "" {
			t.Errorf("%s: unexpected stderr %q", flag, errs)
		}
	}
}

// TestNotImplementedYet pins the temporary behaviour for any other
// invocation: a message on stderr and exit code 2. Delete it once lookups land.
func TestNotImplementedYet(t *testing.T) {
	code, out, errs := runCapture()
	if code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	if out != "" {
		t.Errorf("unexpected stdout %q", out)
	}
	if !strings.HasPrefix(errs, "checkip: ") {
		t.Errorf("stderr should start with %q, got %q", "checkip: ", errs)
	}
}

// TestHelp checks that -h and --help print the usage on stdout and exit 0.
func TestHelp(t *testing.T) {
	for _, flag := range []string{"-h", "--help"} {
		code, out, errs := runCapture(flag)
		if code != 0 || !strings.HasPrefix(out, "usage: checkip") || errs != "" {
			t.Errorf("%s: code=%d stderr=%q stdout starts %q", flag, code, errs, out[:min(len(out), 20)])
		}
	}
}

// TestBadFlags checks that a bad command line exits 2 with a one-line reason
// and a pointer to --help, and prints nothing on stdout.
func TestBadFlags(t *testing.T) {
	for _, args := range [][]string{{"--nope"}, {"-4", "-6"}, {"--timeout", "x"}} {
		code, out, errs := runCapture(args...)
		if code != 2 || out != "" || !strings.HasPrefix(errs, "checkip: ") || !strings.HasSuffix(errs, "try 'checkip --help'\n") {
			t.Errorf("%v: code=%d stdout=%q stderr=%q", args, code, out, errs)
		}
	}
}
