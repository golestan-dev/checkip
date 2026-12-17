package main

import (
	"bytes"
	"strings"
	"testing"
)

func runCapture(args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = run(args, &out, &errb)
	return code, out.String(), errb.String()
}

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
