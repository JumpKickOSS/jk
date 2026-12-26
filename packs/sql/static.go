package sqlpack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"jumpkick.build/jk/packs/sql/catalog"
	"jumpkick.build/jk/packs/sql/pgwasm"
)

// File is one SQL file to apply: its workspace-relative path and content.
type File struct {
	Path string
	Src  []byte
}

// Build is static mode: the catalog that applying files in order makes, with every statement
// it could not follow named in Problems and counted in NotFollowed. A file in another dialect
// than PostgreSQL is not applied (each of its statements is counted, the file named once).
func Build(ctx context.Context, p *pgwasm.Parser, files []File) *catalog.Catalog {
	cat := &catalog.Catalog{Dialect: DialectPostgres, Parser: pgwasm.Name, Source: "static"}
	in := newInterp(cat, false)
	h := sha256.New()
	for _, f := range files {
		h.Write([]byte(f.Path))
		h.Write([]byte{0})
		h.Write(f.Src)
		h.Write([]byte{0})
		cat.Files = append(cat.Files, f.Path)
		readInto(ctx, p, in, f.Path, string(f.Src), func(o outcome, st Stmt, why string) {
			switch o {
			case applied:
				cat.Applied++
			case ignored:
				cat.Ignored++
			case refused:
				cat.NotFollowed++
				cat.Problems = append(cat.Problems, catalog.Problem{Span: catalog.Span{File: f.Path, Line: st.Line}, What: why, Statement: firstLine(st.Text)})
			}
		})
	}
	cat.Inputs = "sha256:" + hex.EncodeToString(h.Sum(nil))
	return cat
}

// readInto splits one file and applies each statement to in, reporting each one's outcome
// (refused with why). A statement PostgreSQL's parser rejects, and every statement of a file
// in another dialect, is refused and read by the floor instead when in.effects is set.
func readInto(ctx context.Context, p *pgwasm.Parser, in *interp, path, src string, report func(outcome, Stmt, string)) {
	dialect := Sniff(src)
	effects := in.effects
	if dialect == DialectSQLServer {
		src = endBatches(src)
	}
	for _, st := range Split(src) {
		switch st.Kind {
		case StmtPsql:
			report(ignored, st, "")
			continue
		case StmtCopyData:
			report(ignored, st, "")
			continue
		}
		if dialect != DialectPostgres {
			if effects != nil {
				floorInto(st, effects)
			}
			report(refused, st, dialect+" SQL (no exact parser for it in jkd)")
			continue
		}
		tree, err := p.Parse(ctx, st.Text)
		if err != nil {
			var se *pgwasm.SyntaxError
			why := "a statement the parser could not run: " + err.Error()
			if errors.As(err, &se) {
				why = "a syntax error: " + se.Message
			}
			if effects != nil {
				floorInto(st, effects)
			}
			report(refused, st, why)
			continue
		}
		var parsed struct {
			Stmts []struct {
				Stmt json.RawMessage `json:"stmt"`
			} `json:"stmts"`
		}
		if err := json.Unmarshal(tree, &parsed); err != nil {
			report(refused, st, "a tree it could not read: "+err.Error())
			continue
		}
		for _, raw := range parsed.Stmts {
			var stmt any
			if err := json.Unmarshal(raw.Stmt, &stmt); err != nil {
				report(refused, st, "a tree it could not read: "+err.Error())
				continue
			}
			if effects != nil {
				in.effects = func(e Effect) {
					if e.At >= 0 {
						e.At += st.Offset
					} else { // not written in the statement: its first line
						e.At, e.Len = st.Offset, 0
					}
					effects(e)
				}
			}
			o := in.apply(path, st.Line, st.Text, stmt)
			in.effects = effects
			report(o, st, in.why)
		}
	}
}

// floorInto reads a statement with the floor, its effects placed in the file.
func floorInto(st Stmt, effects func(Effect)) {
	floor(st.Text, func(e Effect) {
		e.At += st.Offset
		e.floor = true
		effects(e)
	})
}

// firstLine is a statement's first line, cut to 120 bytes.
func firstLine(text string) string {
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = text[:i] + " …"
	}
	if len(text) > 120 {
		cut := 117
		for cut > 0 && text[cut]&0xC0 == 0x80 {
			cut--
		}
		text = text[:cut] + "…"
	}
	return text
}
