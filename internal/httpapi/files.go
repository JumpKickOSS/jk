package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"time"

	"jumpkick.build/jk/internal/httpapi/static"
	"jumpkick.build/jk/internal/srctree"
)

// The file viewer's routes: a workspace's source files, read only. What is served is
// internal/srctree's to say; `dir` names a workspace the daemon knows, `path` a file in it.

// tree is GET /api/project/tree: one directory's listing.
func (s *Server) tree(w http.ResponseWriter, r *http.Request) {
	s.withTree(w, r, func(t *srctree.Tree, path string) {
		l, err := t.List(path)
		if err != nil {
			s.failFile(w, err)
			return
		}
		s.writeLarge(w, r, l)
	})
}

// file is GET /api/project/file: a file as text.
func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	s.withTree(w, r, func(t *srctree.Tree, path string) {
		f, err := t.Text(path)
		if err != nil {
			s.failFile(w, err)
			return
		}
		s.writeLarge(w, r, f)
	})
}

// rawImages are the types a raw file is sent as when its bytes, whatever its name, say so: raster
// images, which carry no script. Everything else is application/octet-stream, SVG and HTML with it.
var rawImages = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true, "image/bmp": true, "image/x-icon": true,
}

// fileRaw is GET /api/project/file/raw: a file's bytes, which no browser runs or shows as a page:
// an attachment, under a policy that allows nothing, of an image's type or none.
func (s *Server) fileRaw(w http.ResponseWriter, r *http.Request) {
	s.withTree(w, r, func(t *srctree.Tree, rel string) {
		f, err := t.Raw(rel)
		if err != nil {
			s.failFile(w, err)
			return
		}
		defer f.Close()
		head := make([]byte, 512)
		n, err := io.ReadFull(f, head)
		if err == nil || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			_, err = f.Seek(0, io.SeekStart)
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		ctype := http.DetectContentType(head[:n])
		if !rawImages[ctype] {
			ctype = "application/octet-stream"
		}
		h := w.Header()
		h.Set("Content-Type", ctype)
		h.Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(path.Base(f.Path)))
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Length", strconv.FormatInt(f.Size, 10))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			return
		}
		// In slices, each under its own write deadline, as writeBody. A file cut short since it was
		// opened ends the connection short of its length, which the client sees.
		rc := http.NewResponseController(w)
		for left := f.Size; left > 0; {
			_ = rc.SetWriteDeadline(time.Now().Add(s.opt.WriteTimeout))
			n, err := io.CopyN(w, f, min(left, 64<<10))
			if left -= n; err != nil {
				return
			}
		}
	})
}

// withTree reads the two parameters, opens the workspace's tree and hands it to do.
func (s *Server) withTree(w http.ResponseWriter, r *http.Request, do func(t *srctree.Tree, path string)) {
	if s.opt.Files == nil {
		unsupported(w)
		return
	}
	q := r.URL.Query()
	if !onlyParams(w, q, "dir", "path") {
		return
	}
	if q.Get("dir") == "" {
		writeError(w, http.StatusBadRequest, "dir is required", CodeInvalidParams, nil)
		return
	}
	t, err := s.opt.Files.Files(r.Context(), q.Get("dir"))
	if err != nil {
		s.fail(w, err)
		return
	}
	defer t.Close()
	do(t, q.Get("path"))
}

// failFile answers a tree's refusal: its reason in data, so the page says it in its own words.
func (s *Server) failFile(w http.ResponseWriter, err error) {
	var e *srctree.Error
	if !errors.As(err, &e) {
		s.fail(w, err)
		return
	}
	status, code := http.StatusNotFound, int64(CodeRequestFailed)
	data := map[string]any{"reason": e.Reason}
	switch e.Reason {
	case srctree.ReasonPath:
		status, code = http.StatusBadRequest, CodeInvalidParams
	case srctree.ReasonTooLarge:
		status = http.StatusRequestEntityTooLarge
		data["size"], data["maxBytes"] = e.Size, e.Max
	case srctree.ReasonBinary:
		status = http.StatusUnsupportedMediaType
		data["size"] = e.Size
	}
	raw, _ := json.Marshal(data)
	writeError(w, status, e.Error(), code, raw)
}

// writeLarge writes v as JSON as writeBody writes a body: a slow client that keeps reading gets
// all of it.
func (s *Server) writeLarge(w http.ResponseWriter, r *http.Request, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		s.fail(w, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		static.Write(w, s.opt.WriteTimeout, b)
	}
}
