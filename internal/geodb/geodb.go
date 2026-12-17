// Package geodb opens the configured MMDB databases and looks addresses up in
// them, turning each record into the named fields that get displayed.
//
// A database listed with a file:// URL is read where it is. Any other
// database is read from "<data dir>/<name>.mmdb", which is where `checkip
// update` puts downloads. Files are memory-mapped by the MMDB reader, so
// opening is cheap and nothing is loaded into RAM up front.
package geodb

import (
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"path/filepath"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"

	"github.com/golestan-dev/checkip/internal/config"
	"github.com/golestan-dev/checkip/internal/render"
	"github.com/golestan-dev/checkip/pkg/mmdbfields"
)

// Set is the group of open databases, in configuration order.
type Set struct {
	dbs []*database
}

// database is one open MMDB file and how to read it.
type database struct {
	name   string
	path   string
	reader *maxminddb.Reader
	fields []config.Field // empty means "show the whole record"
}

// MissingError reports a database file that does not exist.
type MissingError struct {
	Name   string // database name from the config
	Path   string // where it was expected
	Remote bool   // true if `checkip update` can fetch it
}

// Error implements error. For a downloadable database it points the user at
// `checkip update`; a file:// database is the user's own, so it names the path.
func (e *MissingError) Error() string {
	if e.Remote {
		return fmt.Sprintf("database %q is not downloaded yet (run 'checkip update')", e.Name)
	}
	return fmt.Sprintf("database %q: %s: no such file", e.Name, e.Path)
}

// Path returns the file that database d is read from: the file:// path itself,
// or <dataDir>/<name>.mmdb for a downloaded one. remote reports which.
func Path(d config.Database, dataDir string) (path string, remote bool) {
	if p, ok := d.LocalPath(); ok {
		return p, false
	}
	return filepath.Join(dataDir, d.Name+".mmdb"), true
}

// Open opens every database in dbs. dataDir is where downloaded databases
// live; it may be empty if all of them are file:// URLs. Problems with several
// databases are all reported, and a missing file is a *MissingError, which
// errors.As can find in the result. On error nothing stays open.
func Open(dbs []config.Database, dataDir string) (*Set, error) {
	s := &Set{}
	var errs []error
	for _, d := range dbs {
		db, err := openOne(d, dataDir)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		s.dbs = append(s.dbs, db)
	}
	if len(errs) > 0 {
		s.Close()
		return nil, errors.Join(errs...)
	}
	return s, nil
}

// openOne opens a single database.
func openOne(d config.Database, dataDir string) (*database, error) {
	path, remote := Path(d, dataDir)
	if remote && dataDir == "" {
		return nil, fmt.Errorf("database %q: no data directory (set --data-dir, XDG_DATA_HOME or HOME)", d.Name)
	}
	r, err := maxminddb.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, &MissingError{Name: d.Name, Path: path, Remote: remote}
		}
		return nil, fmt.Errorf("database %q: %s: %w", d.Name, path, err)
	}
	return &database{name: d.Name, path: path, reader: r, fields: d.Fields}, nil
}

// Close releases every database. It is safe to call more than once.
func (s *Set) Close() error {
	var errs []error
	for _, db := range s.dbs {
		if err := db.reader.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	s.dbs = nil
	return errors.Join(errs...)
}

// Result is what the databases know about one address.
type Result struct {
	Fields []render.Field // in configuration order; a value is nil when unknown
	Found  bool           // true if at least one database had a record
}

// Lookup reads addr from every database and merges the fields. A database
// with no record for addr still contributes its configured fields with nil
// values, so the output keeps its shape. A database with no fields configured
// shows its whole record, flattened, and contributes nothing when there is none.
func (s *Set) Lookup(addr netip.Addr) (Result, error) {
	addr = addr.Unmap()
	var res Result
	for _, db := range s.dbs {
		rec, found, err := db.record(addr)
		if err != nil {
			return Result{}, fmt.Errorf("database %q: %w", db.name, err)
		}
		res.Found = res.Found || found
		res.Fields = append(res.Fields, db.extract(rec, found)...)
	}
	return res, nil
}

// record fetches addr's record as a generic value.
func (db *database) record(addr netip.Addr) (rec any, found bool, err error) {
	// An IPv4-only tree cannot answer for an IPv6 address; that is "no
	// record", not a failure.
	if db.reader.Metadata.IPVersion == 4 && addr.Is6() {
		return nil, false, nil
	}
	r := db.reader.Lookup(addr)
	if err := r.Err(); err != nil {
		return nil, false, err
	}
	if !r.Found() {
		return nil, false, nil
	}
	if err := r.Decode(&rec); err != nil {
		return nil, false, err
	}
	return rec, true, nil
}

// extract builds the display fields for one database's record.
func (db *database) extract(rec any, found bool) []render.Field {
	if len(db.fields) == 0 {
		if !found {
			return nil
		}
		pairs := mmdbfields.Flatten(rec)
		out := make([]render.Field, len(pairs))
		for i, p := range pairs {
			out[i] = render.Field{Name: p.Path, Value: p.Value}
		}
		return out
	}

	out := make([]render.Field, len(db.fields))
	for i, f := range db.fields {
		out[i].Name = f.Name
		if found {
			if v, ok := mmdbfields.Get(rec, f.Path); ok {
				out[i].Value = v
			}
		}
	}
	return out
}

// Age describes how old one database is.
type Age struct {
	Name  string
	Built time.Time // when the database was built, from its own metadata
}

// Stale returns the databases built more than maxAge before now, in
// configuration order. A maxAge of 0 turns the check off. The build time comes from the database itself rather than the
// file's modification time, which copying or restoring a file can change.
func (s *Set) Stale(maxAge time.Duration, now time.Time) []Age {
	if maxAge <= 0 {
		return nil
	}
	var out []Age
	for _, db := range s.dbs {
		built := db.reader.Metadata.BuildTime()
		if now.Sub(built) > maxAge {
			out = append(out, Age{Name: db.name, Built: built})
		}
	}
	return out
}

// validateRecords is how many records Validate decodes. Reading all of a
// large database would take seconds; this is enough to catch a file that opens
// but is not really a database, or whose data section is damaged at the start.
const validateRecords = 1000

// Validate checks that the file at path is a well-formed MMDB database and
// returns when it was built. Opening it checks the metadata and the size of
// the search tree, so a truncated or non-MMDB file fails there; on top of that
// the first records are decoded. (The reader's own Verify is not used: it
// insists on metadata such as a description that real-world databases omit.)
// `checkip update` runs Validate on a download before it replaces the
// working copy.
func Validate(path string) (built time.Time, err error) {
	r, err := maxminddb.Open(path)
	if err != nil {
		return time.Time{}, err
	}
	defer r.Close()

	n := 0
	for res := range r.Networks() {
		var rec any
		if err := res.Err(); err != nil {
			return time.Time{}, err
		}
		if err := res.Decode(&rec); err != nil {
			return time.Time{}, err
		}
		if n++; n >= validateRecords {
			break
		}
	}
	return r.Metadata.BuildTime(), nil
}
