package release

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/webreq"
)

// download is one release file (a platform archive, a pack's payload) fetched from url into file
// under root. It has as long as it needs while bytes arrive (stalledAfter), and what one attempt
// leaves the next goes on from.
type download struct {
	client *http.Client // nil: jk's own
	url    string
	root   *os.Root
	file   string
	sha256 string
	size   int64 // 0: what the server says, up to maxArchive
	// progress hears a first step naming the URL, then the bytes as they arrive.
	progress func(Step)
}

// maxArchive bounds a download whose size only the server gives.
const maxArchive = 2 << 30

// stalledAfter is how long a request to a release site may bring nothing before it is given up.
var stalledAfter = time.Minute

var errTooLong = errors.New("refused, nothing unpacked")

// siteClient asks a release site: no limit on the whole of an answer, which a slow link may need
// longer for than any that would do (watchStall gives up on a silent one). It goes through the asker's proxy.
func siteClient() *http.Client {
	return &http.Client{Transport: netproxy.Transport(), CheckRedirect: noDowngrade}
}

// watchStall is ctx, cancelled once nothing was heard (alive) for stalledAfter; why turns the
// error that makes into one that says so.
func watchStall(ctx context.Context) (stalling context.Context, alive func(), why func(error) error, stop func()) {
	silent := fmt.Errorf("the site sent nothing for %s", stalledAfter)
	stalling, cancel := context.WithCancelCause(ctx)
	t := time.AfterFunc(stalledAfter, func() { cancel(silent) })
	why = func(err error) error {
		if err != nil && errors.Is(context.Cause(stalling), silent) {
			return silent
		}
		return err
	}
	return stalling, func() { t.Reset(stalledAfter) }, why, func() { t.Stop(); cancel(nil) }
}

// heard calls alive for every read that brings bytes.
type heard struct {
	r     io.Reader
	alive func()
}

func (h heard) Read(b []byte) (int, error) {
	n, err := h.r.Read(b)
	if n > 0 {
		h.alive()
	}
	return n, err
}

// fetch leaves the file whole and of the digest wanted, except that a file downloaded at one go is
// left as the server sent it, for the caller to check and to name what it got. What an earlier
// attempt left may be another site's bytes: when the whole does not have the digest, it is deleted
// and url is asked for all of it, so a site is blamed only for what it served.
func (d download) fetch(ctx context.Context) error {
	resumed, err := d.once(ctx)
	if err != nil || !resumed {
		return err
	}
	in, err := d.root.Open(d.file)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(h, in)
	in.Close()
	if err != nil || hex.EncodeToString(h.Sum(nil)) == d.sha256 {
		return err
	}
	if err := d.root.Remove(d.file); err != nil {
		return err
	}
	_, err = d.once(ctx)
	return err
}

// once is one request. It goes on from a partial file when the server answers a range request with
// 206, and never writes more than the file's size. resumed: the file holds bytes an earlier
// attempt left.
func (d download) once(ctx context.Context) (resumed bool, err error) {
	client := d.client
	if client == nil {
		client = siteClient()
	}
	most := d.size
	if most == 0 {
		most = maxArchive
	}
	var have int64
	if fi, err := d.root.Stat(d.file); err == nil {
		if have = fi.Size(); have > most {
			_ = d.root.Remove(d.file)
			have = 0
		}
	}
	if d.size > 0 && have == d.size {
		return true, nil // complete from an interrupted run; the digest decides
	}
	ctx, alive, why, stop := watchStall(ctx)
	defer stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.url, nil)
	if err != nil {
		return false, err
	}
	if have > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(have, 10)+"-")
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, why(err)
	}
	defer resp.Body.Close()
	alive()
	total := d.size
	flags := os.O_CREATE | os.O_WRONLY
	switch {
	case resp.StatusCode == http.StatusPartialContent && have > 0:
		flags |= os.O_APPEND
		if total == 0 && resp.ContentLength > 0 {
			total = have + resp.ContentLength
		}
		d.progress(Step{Phase: "download", Done: have, Total: total, From: webreq.Redact(d.url), Resumed: true})
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && have > 0 && d.size == 0:
		return true, nil // nothing past what is here; the digest decides
	case resp.StatusCode == http.StatusOK:
		flags |= os.O_TRUNC
		have = 0
		if total == 0 {
			total = max(resp.ContentLength, 0)
		}
		d.progress(Step{Phase: "download", Total: total, From: webreq.Redact(d.url)})
	default:
		return false, errors.New(resp.Status)
	}
	if total > 0 {
		most = min(most, total)
	}
	out, err := d.root.OpenFile(d.file, flags, 0o644)
	if err != nil {
		return false, err
	}
	pr := &progressWriter{done: have, last: have, total: total, report: func(done, total int64) {
		d.progress(Step{Phase: "download", Done: done, Total: total})
	}}
	n, err := io.Copy(io.MultiWriter(out, pr), io.LimitReader(heard{resp.Body, alive}, most-have+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	n += have
	switch {
	case err != nil:
		return false, fmt.Errorf("the download stopped at %s%s (%w); the next attempt resumes it", mib(n), ofTotal(total), why(err))
	case n > most:
		_ = d.root.Remove(d.file)
		return false, fmt.Errorf("%s: the server sent more than the %d bytes the release's file is: %w", webreq.Redact(d.url), most, errTooLong)
	case n < total:
		return false, fmt.Errorf("the download stopped at %d of %d bytes; the next attempt resumes it", n, total)
	}
	if pr.last != n {
		d.progress(Step{Phase: "download", Done: n, Total: max(total, n)})
	}
	return have > 0, nil
}

func ofTotal(total int64) string {
	if total <= 0 {
		return ""
	}
	return " of " + strings.TrimSpace(mib(total))
}
