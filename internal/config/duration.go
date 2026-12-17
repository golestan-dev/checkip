// duration.go defines the Duration type used for the timeout and stale_after
// settings, which accepts a "d" (days) unit on top of Go's duration syntax.

package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Duration is a time.Duration that reads from TOML strings such as "3s",
// "1h30m" or "45d". The "d" unit is an addition to Go's syntax and means
// exactly 24 hours. Negative values are rejected.
type Duration time.Duration

// Std returns d as a standard time.Duration.
func (d Duration) Std() time.Duration { return time.Duration(d) }

// String formats d like time.Duration does, for use in messages.
func (d Duration) String() string { return time.Duration(d).String() }

// UnmarshalText implements encoding.TextUnmarshaler, which the TOML decoder
// calls for string values.
func (d *Duration) UnmarshalText(text []byte) error {
	v, err := parseDuration(string(text))
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// maxDays is 100 years, a limit that keeps days*24h far inside the range of
// time.Duration (about 292 years) so the multiplication cannot overflow.
const maxDays = 36500

// parseDuration parses Go duration syntax plus whole days ("45d").
func parseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, errors.New("empty duration")
	}

	// No Go duration unit ends in 'd', so a trailing 'd' can only mean days.
	if n, ok := strings.CutSuffix(s, "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil || days < 0 || days > maxDays {
			return 0, fmt.Errorf("invalid duration %q (days must be a whole number from 0 to %d)", s, maxDays)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}

	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q (examples: \"3s\", \"1h30m\", \"45d\")", s)
	}
	if d < 0 {
		return 0, fmt.Errorf("negative duration %q", s)
	}
	return d, nil
}
