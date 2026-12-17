// main_config_test.go drives `checkip config path|init|check` end to end,
// with the config locator pointed at a temporary directory.

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/golestan-dev/checkip/internal/config"
)

// useEnv points the program at a private environment and system path for one
// test, and restores the real locator afterwards. It returns the directory
// holding the per-user config.
func useEnv(t *testing.T, vars map[string]string) (xdg string) {
	t.Helper()
	dir := t.TempDir()
	xdg = filepath.Join(dir, "xdg")
	all := map[string]string{"XDG_CONFIG_HOME": xdg}
	for k, v := range vars {
		all[k] = v
	}
	old := locator
	locator = config.Locator{
		Getenv: func(k string) string { return all[k] },
		System: filepath.Join(dir, "etc-checkip.toml"),
	}
	t.Cleanup(func() { locator = old })
	return xdg
}

// TestConfigPathAndCheckDefaults covers the no-file case.
func TestConfigPathAndCheckDefaults(t *testing.T) {
	useEnv(t, nil)

	code, out, errs := runCapture("config", "path")
	if code != 0 || out != "(built-in defaults)\n" || errs != "" {
		t.Errorf("config path = %d %q %q", code, out, errs)
	}
	code, out, errs = runCapture("config", "check")
	if code != 0 || out != "ok: (built-in defaults)\n" || errs != "" {
		t.Errorf("config check = %d %q %q", code, out, errs)
	}
}

// TestConfigInitThenUse covers init, a second init, and path/check on the new file.
func TestConfigInitThenUse(t *testing.T) {
	xdg := useEnv(t, nil)
	want := filepath.Join(xdg, "checkip", "config.toml")

	code, out, errs := runCapture("config", "init")
	if code != 0 || out != "wrote "+want+"\n" || errs != "" {
		t.Fatalf("config init = %d %q %q", code, out, errs)
	}
	got, err := os.ReadFile(want)
	if err != nil || string(got) != config.DefaultTOML() {
		t.Fatalf("init wrote the wrong content (err=%v)", err)
	}

	code, out, _ = runCapture("config", "path")
	if code != 0 || out != want+"\n" {
		t.Errorf("config path = %d %q, want %q", code, out, want)
	}
	code, out, _ = runCapture("config", "check")
	if code != 0 || out != "ok: "+want+"\n" {
		t.Errorf("config check = %d %q", code, out)
	}

	// Running init again must refuse, exit 2, and keep the file.
	code, out, errs = runCapture("config", "init")
	if code != 2 || out != "" || !strings.Contains(errs, "already exists") {
		t.Errorf("second init = %d %q %q", code, out, errs)
	}
}

// TestConfigInitWithoutHome checks the error when there is nowhere to write.
func TestConfigInitWithoutHome(t *testing.T) {
	useEnv(t, map[string]string{"XDG_CONFIG_HOME": ""})
	code, out, errs := runCapture("config", "init")
	if code != 2 || out != "" || !strings.HasPrefix(errs, "checkip: ") {
		t.Errorf("config init = %d %q %q", code, out, errs)
	}
}

// TestConfigInitUnwritable checks that a filesystem error is reported with exit 2.
func TestConfigInitUnwritable(t *testing.T) {
	xdg := useEnv(t, nil)
	if err := os.MkdirAll(filepath.Dir(xdg), 0o755); err != nil {
		t.Fatal(err)
	}
	// A regular file where the directory should be makes MkdirAll fail.
	if err := os.WriteFile(xdg, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errs := runCapture("config", "init")
	if code != 2 || !strings.HasPrefix(errs, "checkip: ") {
		t.Errorf("config init = %d %q", code, errs)
	}
}

// TestConfigCheckFromEnv checks that $CHECKIP_CONFIG is honoured and that a
// broken or missing file is an exit-2 error.
func TestConfigCheckFromEnv(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.toml")
	bad := filepath.Join(dir, "bad.toml")
	os.WriteFile(good, []byte(`timeout = "9s"`), 0o644)
	os.WriteFile(bad, []byte(`timeout = "0s"`), 0o644)

	useEnv(t, map[string]string{config.EnvVar: good})
	if code, out, _ := runCapture("config", "check"); code != 0 || out != "ok: "+good+"\n" {
		t.Errorf("good: %d %q", code, out)
	}

	useEnv(t, map[string]string{config.EnvVar: bad})
	code, out, errs := runCapture("config", "check")
	if code != 2 || out != "" || !strings.Contains(errs, "bad.toml") || !strings.Contains(errs, "timeout") {
		t.Errorf("bad: %d %q %q", code, out, errs)
	}
	if code, _, errs = runCapture("config", "path"); code != 0 {
		// path only locates the file; it does not validate it.
		t.Errorf("config path on an invalid file = %d %q, want 0", code, errs)
	}

	useEnv(t, map[string]string{config.EnvVar: filepath.Join(dir, "missing.toml")})
	for _, sub := range []string{"path", "check"} {
		code, out, errs = runCapture("config", sub)
		if code != 2 || out != "" || !strings.Contains(errs, "missing.toml") {
			t.Errorf("missing, %s: %d %q %q", sub, code, out, errs)
		}
	}
}

// TestConfigUsage checks the bad command lines.
func TestConfigUsage(t *testing.T) {
	useEnv(t, nil)
	for _, args := range [][]string{
		{"config"},
		{"config", "path", "extra"},
		{"config", "frobnicate"},
	} {
		code, out, errs := runCapture(args...)
		if code != 2 || out != "" || !strings.Contains(errs, "usage: checkip config path|init|check") {
			t.Errorf("%v = %d %q %q", args, code, out, errs)
		}
	}
}

// TestConfigDashC checks that -c reaches the config subcommands: path and
// check use it, init writes to it, and flags are applied before checking.
func TestConfigDashC(t *testing.T) {
	useEnv(t, nil)
	p := filepath.Join(t.TempDir(), "sub", "mine.toml")

	if code, out, errs := runCapture("config", "init", "-c", p); code != 0 || out != "wrote "+p+"\n" {
		t.Fatalf("init -c: %d %q %q", code, out, errs)
	}
	if code, out, _ := runCapture("config", "path", "-c", p); code != 0 || out != p+"\n" {
		t.Errorf("path -c: %d %q", code, out)
	}
	if code, out, _ := runCapture("config", "check", "-c", p); code != 0 || out != "ok: "+p+"\n" {
		t.Errorf("check -c: %d %q", code, out)
	}
	code, _, errs := runCapture("config", "check", "-c", p, "--timeout", "0s")
	if code != 2 || !strings.Contains(errs, "timeout must be greater than 0") {
		t.Errorf("check with a bad flag: %d %q", code, errs)
	}
	if code, _, _ := runCapture("config", "path", "-c", p+".missing"); code != 2 {
		t.Errorf("missing -c file: code %d, want 2", code)
	}
}
