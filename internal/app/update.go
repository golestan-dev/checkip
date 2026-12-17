// update.go implements `checkip update [name]...`.

package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golestan-dev/checkip/internal/cli"
	"github.com/golestan-dev/checkip/internal/config"
	"github.com/golestan-dev/checkip/internal/geodb"
	"github.com/golestan-dev/checkip/pkg/fetch"
)

// Update downloads the configured databases that have changed on the server.
// With names in inv.Args only those are updated, otherwise all of them.
// Databases given as file:// URLs are the user's own and are never touched.
//
// One line per database goes to stdout. A database that fails is reported on
// stderr and the others are still tried; the exit code is then ExitError. The
// old copy of a failed database stays in use.
func Update(ctx context.Context, inv *cli.Invocation, env Env) int {
	cfg, _, err := inv.Config(env.Locator)
	if err != nil {
		return fail(env, err)
	}
	selected, err := selectDatabases(cfg, inv.Args)
	if err != nil {
		return fail(env, err)
	}

	dataDir := env.Locator.DataDir(inv.DataDir)
	code := ExitOK
	for _, d := range selected {
		path, remote := geodb.Path(d, dataDir)
		if !remote {
			fmt.Fprintf(env.Stdout, "%s: local file, nothing to download\n", d.Name)
			continue
		}
		if dataDir == "" {
			fmt.Fprintf(env.Stderr, "checkip: %s: no data directory (set --data-dir, XDG_DATA_HOME or HOME)\n", d.Name)
			code = ExitError
			continue
		}

		var built time.Time
		res, err := fetch.Download(ctx, d.URL, path, fetch.Options{
			Timeout:   cfg.Timeout.Std(),
			UserAgent: env.UserAgent,
			Validate: func(p string) (err error) {
				built, err = geodb.Validate(p)
				return err
			},
		})
		switch {
		case err != nil:
			fmt.Fprintf(env.Stderr, "checkip: %s: %v\n", d.Name, err)
			code = ExitError
		case res.Status == fetch.NotModified:
			fmt.Fprintf(env.Stdout, "%s: up to date\n", d.Name)
		default:
			fmt.Fprintf(env.Stdout, "%s: updated (%s, built %s)\n", d.Name, humanSize(res.Size), built.Format(time.DateOnly))
		}
	}
	return code
}

// selectDatabases returns the databases named in names, in configuration
// order, or all of them when names is empty. An unknown name is an error that
// lists the known ones.
func selectDatabases(cfg *config.Config, names []string) ([]config.Database, error) {
	if len(names) == 0 {
		return cfg.Databases, nil
	}
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	var out []config.Database
	var known []string
	for _, d := range cfg.Databases {
		known = append(known, d.Name)
		if want[d.Name] {
			out = append(out, d)
			delete(want, d.Name)
		}
	}
	if len(want) > 0 {
		var unknown []string
		for _, n := range names { // report in the order given
			if want[n] {
				unknown = append(unknown, fmt.Sprintf("%q", n))
				delete(want, n)
			}
		}
		return nil, errors.New("unknown database " + strings.Join(unknown, ", ") + " (configured: " + strings.Join(known, ", ") + ")")
	}
	return out, nil
}

// humanSize formats a byte count like "512 B", "3.4 KB" or "28.1 MB".
func humanSize(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 3; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}
