package toolchain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"jumpkick.build/jk/internal/webreq"
)

// RetryPolicy says how often and how patiently a request is retried. Network errors, HTTP 408,
// 425, 429 and 5xx are retried; a Retry-After header (seconds or an HTTP date) is honoured up to
// MaxRetryAfter, and a longer one fails at once rather than hang a build.
type RetryPolicy struct {
	Attempts      int           // total tries; default 5
	Base          time.Duration // first pause; default 500ms, doubling
	Max           time.Duration // longest backoff pause; default 30s
	MaxRetryAfter time.Duration // longest Retry-After honoured; default 2m
}

func (p RetryPolicy) withDefaults() RetryPolicy {
	if p.Attempts <= 0 {
		p.Attempts = 5
	}
	if p.Base <= 0 {
		p.Base = 500 * time.Millisecond
	}
	if p.Max <= 0 {
		p.Max = 30 * time.Second
	}
	if p.MaxRetryAfter <= 0 {
		p.MaxRetryAfter = 2 * time.Minute
	}
	return p
}

func retryable(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooEarly ||
		status == http.StatusTooManyRequests || status >= 500
}

// retryAfter reads Retry-After; 0 when absent.
func retryAfter(resp *http.Response, now time.Time) time.Duration {
	h := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if h == "" {
		return 0
	}
	if n, err := strconv.Atoi(h); err == nil && n >= 0 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

// retry runs fn until it succeeds, says not to retry, or the attempts run out. fn returns whether
// a failure may be retried and how long the server asked to wait.
func (s *Service) retry(ctx context.Context, fn func() (bool, time.Duration, error)) error {
	p := s.retryPolicy
	var last error
	for i := range p.Attempts {
		again, wait, err := fn()
		if err == nil {
			return nil
		}
		last = err
		if !again || ctx.Err() != nil || i == p.Attempts-1 {
			break
		}
		if wait > p.MaxRetryAfter {
			return fmt.Errorf("%w (server asked to wait %s)", err, wait.Round(time.Second))
		}
		if wait == 0 {
			wait = p.Base << i
			if wait > p.Max || wait <= 0 {
				wait = p.Max
			}
		}
		if err := s.sleep(ctx, wait); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return last
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// partMeta is kept beside a partial download so a resume asks for the same bytes (If-Range).
type partMeta struct {
	URL          string `json:"url"`
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"lastModified,omitempty"`
}

// Download fetches url into the file part under the service's retry policy (network errors, HTTP
// 408, 425, 429 and 5xx retried with backoff, Retry-After honoured), resuming what part already
// holds. size, when known, bounds the body. It returns the file's size; the caller verifies the
// digest. jkd's package fetcher uses it for package files.
func (s *Service) Download(ctx context.Context, url, part string, size int64) (int64, error) {
	return s.download(ctx, url, part, size, nil)
}

// DownloadWith is Download with headers added to every request (an Authorization the caller
// looked up for url's origin). The client drops an Authorization on a redirect to another origin, and they are
// never logged or kept beside the partial.
func (s *Service) DownloadWith(ctx context.Context, url, part string, size int64, header http.Header) (int64, error) {
	return s.downloadWith(ctx, url, part, size, nil, header, nil)
}

// Attempts observes each request a download sends, its retries included: Sent before one goes out
// (an error stops the download unsent: a host that is cooling down), Answered with the status and
// the Retry-After header (as sent, "" when absent) of an answer that is not the body (an error
// stops the retries: a rate limit whose pause is a quota window, not one to wait out here).
type Attempts interface {
	Sent() error
	Answered(status int, retryAfter string) error
}

// DownloadObserved is DownloadWith with every request reported to obs.
func (s *Service) DownloadObserved(ctx context.Context, url, part string, size int64, header http.Header, obs Attempts) (int64, error) {
	return s.downloadWith(ctx, url, part, size, nil, header, obs)
}

// download fetches url into part, resuming what part already holds. It returns the file's size.
// A server that ignores the range, or whose validator changed, sends the whole body and part is
// rewritten from the start.
func (s *Service) download(ctx context.Context, url, part string, size int64, progress func(done, total int64)) (int64, error) {
	return s.downloadWith(ctx, url, part, size, progress, nil, nil)
}

func (s *Service) downloadWith(ctx context.Context, url, part string, size int64, progress func(done, total int64), header http.Header, obs Attempts) (int64, error) {
	metaPath := part + ".meta"
	named := webreq.Redact(url) // what a message calls it
	var meta partMeta
	if b, err := os.ReadFile(metaPath); err == nil {
		_ = json.Unmarshal(b, &meta)
	}
	if meta.URL != url {
		// A partial of other bytes, or no record of what it is: start over.
		_ = os.Remove(part)
		meta = partMeta{URL: url}
	}
	var have int64
	unreachable := 0
	err := s.retry(ctx, func() (bool, time.Duration, error) {
		// Each attempt ends when nothing arrives for the stall timeout: a connection that stays
		// open and sends nothing is retried (resuming), never waited on for good.
		actx, cancel := context.WithCancel(ctx)
		defer cancel()
		stalled := false
		var stallMu sync.Mutex
		watchdog := time.AfterFunc(s.stall, func() { stallMu.Lock(); stalled = true; stallMu.Unlock(); cancel() })
		defer watchdog.Stop()
		stallErr := func(err error) error {
			stallMu.Lock()
			defer stallMu.Unlock()
			if stalled && ctx.Err() == nil {
				return fmt.Errorf("%s: nothing received for %s", named, s.stall)
			}
			return err
		}
		f, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return false, 0, err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return false, 0, err
		}
		have = st.Size()
		if size > 0 && have == size {
			return false, 0, nil
		}
		if size > 0 && have > size {
			if err := f.Truncate(0); err != nil {
				return false, 0, err
			}
			have = 0
		}
		req, err := http.NewRequestWithContext(actx, http.MethodGet, url, nil)
		if err != nil {
			return false, 0, err
		}
		for k, vs := range header {
			for _, v := range vs {
				req.Header.Add(k, v)
			}
		}
		if have > 0 {
			req.Header.Set("Range", "bytes="+strconv.FormatInt(have, 10)+"-")
			if meta.ETag != "" {
				req.Header.Set("If-Range", meta.ETag)
			} else if meta.LastModified != "" {
				req.Header.Set("If-Range", meta.LastModified)
			}
		}
		if obs != nil {
			if err := obs.Sent(); err != nil {
				return false, 0, err
			}
		}
		resp, err := s.http.Do(req)
		if err != nil {
			err = fmt.Errorf("%s: %w", named, webreq.Cause(err))
			if isUnreachable(err) {
				// No route, no name, refused: the network or the host is not there. One more
				// try, then say so, rather than back off for half a minute; a connection that
				// timed out (packets dropped) has had its chance already.
				unreachable++
				return unreachable < 2 && !isTimeout(err), 0, err
			}
			return true, 0, stallErr(err)
		}
		defer resp.Body.Close()
		if obs != nil && resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			if err := obs.Answered(resp.StatusCode, resp.Header.Get("Retry-After")); err != nil {
				return false, 0, err
			}
		}
		switch resp.StatusCode {
		case http.StatusOK:
			if err := f.Truncate(0); err != nil {
				return false, 0, err
			}
			have = 0
		case http.StatusPartialContent:
			start, ok := contentRangeStart(resp.Header.Get("Content-Range"))
			if !ok || start != have {
				// Not the bytes asked for: drop the partial and ask again from zero.
				_ = f.Truncate(0)
				have = 0
				return true, 0, fmt.Errorf("%s: unexpected Content-Range %q", named, resp.Header.Get("Content-Range"))
			}
		case http.StatusRequestedRangeNotSatisfiable:
			if have > 0 && (size == 0 || have == size) {
				return false, 0, nil // already whole; the digest decides
			}
			_ = f.Truncate(0)
			have = 0
			return true, 0, fmt.Errorf("%s: HTTP 416", named)
		default:
			return retryable(resp.StatusCode), retryAfter(resp, s.now()), fmt.Errorf("%s: HTTP %d", named, resp.StatusCode)
		}
		meta.ETag = resp.Header.Get("ETag")
		meta.LastModified = resp.Header.Get("Last-Modified")
		s.writeJSON(metaPath, meta)
		total := size
		if total == 0 && resp.ContentLength > 0 {
			total = have + resp.ContentLength
		}
		if _, err := f.Seek(have, io.SeekStart); err != nil {
			return false, 0, err
		}
		buf := make([]byte, 128<<10)
		for {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				watchdog.Reset(s.stall)
				if _, werr := f.Write(buf[:n]); werr != nil {
					return false, 0, werr
				}
				have += int64(n)
				if size > 0 && have > size {
					return false, 0, fmt.Errorf("%s: more than the %d bytes the catalog lists", named, size)
				}
				if progress != nil {
					progress(have, total)
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				return true, 0, stallErr(fmt.Errorf("%s: %w", named, rerr)) // keep what arrived; the next try resumes
			}
		}
		if size > 0 && have != size {
			return true, 0, fmt.Errorf("%s: %d of %d bytes: %w", named, have, size, io.ErrUnexpectedEOF)
		}
		return false, 0, f.Sync()
	})
	if err != nil {
		if fi, serr := os.Stat(part); serr == nil && fi.Size() == 0 {
			// Nothing arrived: leave nothing behind.
			_ = os.Remove(part)
			_ = os.Remove(metaPath)
		}
	}
	return have, err
}

// isTimeout reports a network operation that timed out.
func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// isUnreachable reports an error that says the network or the host is not there: a name that
// does not resolve, a connection refused, no route, a dial that timed out.
func isUnreachable(err error) bool {
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return true
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return true
	}
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH)
}

func contentRangeStart(h string) (int64, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(h), "bytes ")
	if !ok {
		return 0, false
	}
	a, _, ok := strings.Cut(rest, "-")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(a, 10, 64)
	return n, err == nil
}

// Errors callers can test with errors.Is.
var (
	ErrDigestMismatch = errors.New("digest mismatch")
	ErrBadSignature   = errors.New("bad signature")
	ErrUnverified     = errors.New("no checksum vouches for this download")
	ErrNotFound       = errors.New("no toolchain satisfies the request")
	ErrOffline        = errors.New("offline")
	ErrUnsafeArchive  = errors.New("unsafe archive")
	ErrNeedDecoder    = errors.New("no decoder for this archive format")
	ErrUnknownKind    = errors.New("unknown toolchain kind")
	ErrNotManaged     = errors.New("not a toolchain this store installed")
)
