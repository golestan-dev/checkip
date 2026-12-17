// Package app runs checkip's commands. It joins the pieces that the other
// packages provide (config, targets, databases, rendering) and decides what
// is printed where and which exit code results. Everything it touches that
// is outside the process arrives through Env, so tests can supply fakes.
package app

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/golestan-dev/checkip/internal/cli"
	"github.com/golestan-dev/checkip/internal/config"
	"github.com/golestan-dev/checkip/internal/geodb"
	"github.com/golestan-dev/checkip/internal/render"
	"github.com/golestan-dev/checkip/pkg/ipscope"
	"github.com/golestan-dev/checkip/pkg/target"
)

// Exit codes.
const (
	ExitOK       = 0 // everything worked
	ExitNoRecord = 1 // a global address had no record in any database
	ExitError    = 2 // bad usage, bad config, missing database, failed lookup
)

// Env is everything the commands need from the outside world.
type Env struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Locator        config.Locator
	Resolver       target.Resolver // resolves hostnames; net.DefaultResolver in production
	IsTTY          bool            // stdout is a terminal (for color = "auto")
	NoColor        bool            // the NO_COLOR environment variable is set
	Now            func() time.Time
}

// Lookup runs `checkip [flags] ADDRESS...`: it expands the arguments into
// addresses, looks each one up, and prints the result.
//
// Output goes to stdout. Problems with individual arguments (an unresolvable
// hostname, say) are reported on stderr and the remaining addresses are still
// looked up; the exit code is then ExitError. Otherwise the exit code is
// ExitNoRecord if any global address had no record, else ExitOK.
func Lookup(ctx context.Context, inv *cli.Invocation, env Env) int {
	cfg, _, err := inv.Config(env.Locator)
	if err != nil {
		return fail(env, err)
	}
	opts, err := renderOptions(cfg, env)
	if err != nil {
		return fail(env, err)
	}
	if len(inv.Args) == 0 {
		// Local and public address detection arrive in a later step.
		return fail(env, fmt.Errorf("no address given (looking up this machine's own address is not implemented yet)"))
	}

	dataDir := env.Locator.DataDir(inv.DataDir)
	dbs, err := geodb.Open(cfg.Databases, dataDir)
	if err != nil {
		return fail(env, err)
	}
	defer dbs.Close()
	warnStale(env, cfg, dbs, dataDir)

	exp := target.Expander{Resolver: env.Resolver, Family: inv.Family, Timeout: cfg.Timeout.Std()}
	targets, argErrs := exp.Expand(ctx, inv.Args, env.Stdin)
	code := ExitOK
	for _, e := range argErrs {
		fmt.Fprintf(env.Stderr, "checkip: %v\n", e)
		code = ExitError
	}

	recs := make([]render.Record, 0, len(targets))
	for _, t := range targets {
		rec, found, err := lookupOne(dbs, t)
		if err != nil {
			fmt.Fprintf(env.Stderr, "checkip: %s: %v\n", t.IP, err)
			code = ExitError
			continue
		}
		if !found && code == ExitOK {
			code = ExitNoRecord
		}
		recs = append(recs, rec)
	}

	if err := render.Write(env.Stdout, recs, opts); err != nil {
		return fail(env, err)
	}
	return code
}

// lookupOne builds the record for one target. An address that is not globally
// routable is not looked up (the databases cannot know it): it carries its
// scope instead, and counts as found so it does not cause a failing exit code.
func lookupOne(dbs *geodb.Set, t target.Target) (rec render.Record, found bool, err error) {
	rec = render.Record{IP: t.IP, Source: t.Source}
	if scope := ipscope.Of(t.IP); scope != "" {
		rec.Scope = scope
		return rec, true, nil
	}
	res, err := dbs.Lookup(t.IP)
	if err != nil {
		return rec, false, err
	}
	rec.Fields = res.Fields
	return rec, res.Found, nil
}

// renderOptions turns the output section of the config into render.Options.
func renderOptions(cfg *config.Config, env Env) (render.Options, error) {
	format, err := render.ParseFormat(cfg.Output.Format)
	if err != nil {
		return render.Options{}, err
	}
	color, err := render.ResolveColor(cfg.Output.Color, env.IsTTY, env.NoColor)
	if err != nil {
		return render.Options{}, err
	}
	tpl, err := render.ParseTemplate(cfg.Output.Short)
	if err != nil {
		return render.Options{}, err
	}
	return render.Options{Format: format, Color: color, Template: tpl, Missing: cfg.Output.Missing}, nil
}

// warnStale prints a warning on stderr for each database older than the
// configured limit. It never changes the exit code: old data is still data.
func warnStale(env Env, cfg *config.Config, dbs *geodb.Set, dataDir string) {
	now := env.Now()
	for _, a := range dbs.Stale(cfg.StaleAfter.Std(), now) {
		days := int(now.Sub(a.Built).Hours() / 24)
		hint := ""
		if isRemote(cfg, a.Name, dataDir) {
			hint = "; run 'checkip update'"
		}
		fmt.Fprintf(env.Stderr, "checkip: warning: database %q is %d days old (built %s)%s\n",
			a.Name, days, a.Built.Format(time.DateOnly), hint)
	}
}

// isRemote reports whether the named database is one that `update` manages.
func isRemote(cfg *config.Config, name, dataDir string) bool {
	for _, d := range cfg.Databases {
		if d.Name == name {
			_, remote := geodb.Path(d, dataDir)
			return remote
		}
	}
	return false
}

// fail prints err as "checkip: ..." on stderr and returns ExitError.
func fail(env Env, err error) int {
	fmt.Fprintf(env.Stderr, "checkip: %v\n", err)
	return ExitError
}
