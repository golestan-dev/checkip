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
