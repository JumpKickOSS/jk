package pack

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/protocol"
)

// What an action's processes print or report is masked (secrets.Set.Line) before jk keeps it: a
// captured stream line by line as it is written (capture), a report file, which the tool or its worker
// writes itself, as soon as the run ends (maskReports): before a pack reads it, before it is digested
// and so before a store, here or on a remote cache, takes it. The digests a record holds, and what
// depends on a report, are of the masked text. Both are files only their owner reads.
//
// A report outside jk's output tree is the tool's own file, in the project and beside what else the tool
// wrote there: it stays as it is, and a result that holds a secret in one is not stored.
//
// Every other output is the action's product, and is kept as it was made.

const reportMode fs.FileMode = 0o600

// eachReport calls each with the regular files of pa's reports, and whether they are in jk's output tree.
// A report that is not there has none.
func eachReport(pa *PlannedAction, outs map[string]OutputInfo, each func(o protocol.OutputDecl, own bool, file string) error) error {
	seen := map[string]bool{}
	for _, r := range pa.Reports {
		if r.Format == protocol.ReportGraph || seen[r.Output] {
			continue // facts of the sources, which no process printed
		}
		seen[r.Output] = true
		info, ok := outs[r.Output]
		if !ok {
			continue
		}
		var decl protocol.OutputDecl
		for _, o := range pa.Outputs {
			if o.Name == r.Output {
				decl = o
			}
		}
		own := decl.Base == "" || decl.Base == protocol.BaseOut
		if err := filepath.WalkDir(info.Path, func(f string, de fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if !de.Type().IsRegular() {
				return nil
			}
			return each(decl, own, f)
		}); err != nil {
			return fmt.Errorf("report %s: %w", r.Output, err)
		}
	}
	return nil
}

// maskReports masks what pa's run reported, and says why the result may not be stored ("" when it may).
// A report that cannot be masked is removed, and the error is the step's.
func (x *Executor) maskReports(pa *PlannedAction, outs map[string]OutputInfo) (unstorable string, err error) {
	err = eachReport(pa, outs, func(o protocol.OutputDecl, own bool, file string) error {
		if !own {
			if o.Store == protocol.StoreDigest || unstorable != "" {
				return nil
			}
			holds, err := x.holdsSecret(file)
			if holds {
				unstorable = "its report " + filepath.Base(file) + " holds a secret, and is the tool's own file"
			}
			return err
		}
		if err := x.maskFile(file); err != nil {
			return errors.Join(fmt.Errorf("a secret could not be masked in %s, which is removed: %w", file, err), os.Remove(file))
		}
		return nil
	})
	return unstorable, err
}

// restoredReports settles the reports a cached result left on disk: their mode, and whether they hold
// what is a secret now though it was none, or none of its maker's, when they were stored. Such a result is
// no answer: the action runs, and what it stores is masked.
func (x *Executor) restoredReports(pa *PlannedAction, outs map[string]OutputInfo) (fit bool, err error) {
	fit = true
	err = eachReport(pa, outs, func(_ protocol.OutputDecl, own bool, file string) error {
		if !own || !fit {
			return nil
		}
		holds, err := x.holdsSecret(file)
		if err != nil {
			return err
		}
		fit = !holds
		return ownerOnly(file)
	})
	return fit, err
}

// ownerOnly takes the others' rights to file away. (A blob linked into place has none.)
func ownerOnly(file string) error {
	fi, err := os.Lstat(file)
	if err != nil || fi.Mode().Perm()&0o077 == 0 {
		return err
	}
	return os.Chmod(file, reportMode)
}

func (x *Executor) holdsSecret(file string) (holds bool, err error) {
	if x.opts.Secrets.Len() == 0 {
		return false, nil
	}
	f, err := os.Open(file)
	if err != nil {
		return false, err
	}
	defer f.Close()
	err = x.maskedLines(f, func(_ []byte, changed bool) error {
		if holds = changed; holds {
			return errStop
		}
		return nil
	})
	if errors.Is(err, errStop) {
		err = nil
	}
	return holds, err
}

// maskFile masks file, a report a tool wrote, in place, and makes it its owner's alone.
func (x *Executor) maskFile(file string) error {
	holds, err := x.holdsSecret(file)
	if err != nil {
		return err
	}
	if !holds {
		return ownerOnly(file)
	}
	in, err := os.Open(file)
	if err != nil {
		return err
	}
	defer in.Close()
	return cas.WriteFileFunc(file, reportMode, func(out *os.File) error {
		w := bufio.NewWriterSize(out, 256<<10)
		if err := x.maskedLines(in, func(line []byte, _ bool) error { _, err := w.Write(line); return err }); err != nil {
			return err
		}
		if err := w.Flush(); err != nil {
			return err
		}
		return in.Close() // Windows replaces no file that is open
	})
}

var errStop = errors.New("stop")

// maskedLines calls each with every line of f, masked, its newline with it, and whether it held a
// secret. A file that is not text (a NUL in its first bytes) comes as it is.
func (x *Executor) maskedLines(f io.Reader, each func(line []byte, changed bool) error) error {
	br := bufio.NewReaderSize(f, 64<<10)
	head, err := br.Peek(8 << 10)
	if err != nil && err != io.EOF {
		return err
	}
	text := bytes.IndexByte(head, 0) < 0
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			out := line
			if text {
				out = x.opts.Secrets.Line(line)
			}
			if err := each(out, !bytes.Equal(out, line)); err != nil {
				return err
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
