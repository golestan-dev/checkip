// Package fetch downloads a file over HTTP(S) only when it has changed, and
// replaces the local copy atomically.
//
// The local file's modification time stands in for the server's version: a
// download sets it to the server's Last-Modified time, and the next request
// sends it back as If-Modified-Since, so an unchanged file costs one small
// "304 Not Modified" reply. The new file is written next to the old one,
// checked by the caller, and moved over it with a rename, so a reader never
// sees a half-written or invalid file and a failed update leaves the old
// copy in place.
package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
)

// DefaultMaxSize bounds a download when Options.MaxSize is zero. The largest
// databases checkip uses are well below 200 MiB.
const DefaultMaxSize = 1 << 30

// Status says what Download did.
type Status int

const (
	Updated     Status = iota // a new copy was downloaded and put in place
	NotModified               // the server's copy is not newer; nothing changed
)

// Result describes a successful Download.
type Result struct {
	Status       Status
	Size         int64     // bytes in the file, after an update
	LastModified time.Time // the server's Last-Modified; zero if it sent none
}

// Options tunes Download.
type Options struct {
	// Timeout limits connecting and waiting for the response headers, and
	// also how long the transfer may go without receiving any data. It does
	// not limit the total time, which depends on the file size. Zero means
	// no limits beyond the context.
	Timeout time.Duration

	// MaxSize is the largest file accepted; zero means DefaultMaxSize.
	MaxSize int64

	// UserAgent is sent with the request. Empty uses Go's default.
	UserAgent string

	// Validate, if set, is called with the path of the downloaded file before
	// it replaces the old one. An error rejects the download.
	Validate func(path string) error
}

// Download fetches rawURL (http or https) into dest. If dest already exists,
// the request is conditional on its modification time. Parent directories of
// dest are created as needed.
//
// The file's modification time is set to the server's Last-Modified. A server
// that sends none gets the time 0 (1970), so the next request is
// unconditional and the file is fetched again rather than assumed current.
func Download(ctx context.Context, rawURL, dest string, o Options) (Result, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Result{}, errors.New("not an http or https URL")
	}
	maxSize := o.MaxSize
	if maxSize <= 0 {
		maxSize = DefaultMaxSize
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return Result{}, err
	}
	if o.UserAgent != "" {
		req.Header.Set("User-Agent", o.UserAgent)
	}
	haveOld := false
	if fi, err := os.Stat(dest); err == nil && fi.Mode().IsRegular() {
		haveOld = true
		req.Header.Set("If-Modified-Since", fi.ModTime().UTC().Format(http.TimeFormat))
	}

	resp, err := client(o.Timeout).Do(req)
	if err != nil {
		return Result{}, unwrapURLError(err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusNotModified && haveOld:
		return Result{Status: NotModified}, nil
	case resp.StatusCode != http.StatusOK:
		return Result{}, fmt.Errorf("HTTP %s", resp.Status)
	}

	// Without a usable Last-Modified, fall back to the epoch (see Download).
	lastMod, _ := http.ParseTime(resp.Header.Get("Last-Modified"))
	mtime := lastMod
	if mtime.IsZero() {
		mtime = time.Unix(0, 0)
	}

	stalled := &atomic.Bool{}
	body := io.Reader(resp.Body)
	if o.Timeout > 0 {
		idle := newIdleReader(resp.Body, o.Timeout, func() { stalled.Store(true); cancel() })
		defer idle.stop()
		body = idle
	}
	size, err := install(body, resp.ContentLength, dest, mtime, maxSize, o.Validate)
	if err != nil && stalled.Load() {
		err = fmt.Errorf("download stalled: no data for %v", o.Timeout)
	}
	if err != nil {
		return Result{}, err
	}
	return Result{Status: Updated, Size: size, LastModified: lastMod}, nil
}

// install writes body to a temporary file beside dest, validates it, sets its
// modification time and renames it into place. The temporary file is removed
// on any failure.
func install(body io.Reader, wantLen int64, dest string, mtime time.Time, maxSize int64, validate func(string) error) (size int64, err error) {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(dest)+".*.tmp")
	if err != nil {
		return 0, err
	}
	defer func() {
		if err != nil {
			tmp.Close() // a no-op if already closed
			os.Remove(tmp.Name())
		}
	}()

	size, err = io.Copy(tmp, io.LimitReader(body, maxSize+1))
	switch {
	case err != nil:
		return 0, err
	case size > maxSize:
		return 0, fmt.Errorf("download is larger than the %d byte limit", maxSize)
	case wantLen >= 0 && size != wantLen:
		return 0, fmt.Errorf("download is incomplete: got %d of %d bytes", size, wantLen)
	}
	if err = tmp.Sync(); err != nil {
		return 0, err
	}
	if err = tmp.Close(); err != nil {
		return 0, err
	}
	if err = os.Chmod(tmp.Name(), 0o644); err != nil {
		return 0, err
	}
	if validate != nil {
		if err = validate(tmp.Name()); err != nil {
			return 0, fmt.Errorf("downloaded file is not valid: %w", err)
		}
	}
	if err = os.Chtimes(tmp.Name(), mtime, mtime); err != nil {
		return 0, err
	}
	if err = os.Rename(tmp.Name(), dest); err != nil {
		return 0, err
	}
	return size, nil
}

// client returns an HTTP client whose connection and header waits are bounded
// by timeout. The body has no overall deadline; see Options.Timeout.
func client(timeout time.Duration) *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableKeepAlives = true
	if timeout > 0 {
		t.DialContext = (&net.Dialer{Timeout: timeout}).DialContext
		t.TLSHandshakeTimeout = timeout
		t.ResponseHeaderTimeout = timeout
	}
	return &http.Client{Transport: t}
}

// idleReader calls onIdle when no Read has completed for d.
type idleReader struct {
	r     io.Reader
	d     time.Duration
	timer *time.Timer
}

// newIdleReader starts the idle clock immediately.
func newIdleReader(r io.Reader, d time.Duration, onIdle func()) *idleReader {
	return &idleReader{r: r, d: d, timer: time.AfterFunc(d, onIdle)}
}

// Read reads from the wrapped reader and restarts the idle clock.
func (i *idleReader) Read(p []byte) (int, error) {
	n, err := i.r.Read(p)
	i.timer.Reset(i.d)
	return n, err
}

// stop cancels the idle clock.
func (i *idleReader) stop() { i.timer.Stop() }

// unwrapURLError drops the *url.Error wrapper, which repeats the URL that the
// caller already prints.
func unwrapURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
