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
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// What an action's processes print or report is masked once, where jk takes it in, and before anything
// shortens, splits or stores it: a line as it is read off the process (proc.Spec.Secrets), an event as a
// worker says it (stepEvents.worker), and a report file, which the tool or its worker writes itself, as
// soon as the run ends (maskReports): before a pack reads it, before it is digested and so before a store,
// here or on a remote cache, takes it. The digests a record holds, and what depends on a report, are of
// the masked text. Captured streams and reports are files only their owner reads.
//
// Where the report is does not matter: one in a tool's own output folder is masked as those in jk's own tree
// are, for jk clears it before each run and nothing but a person reads it again. A report the tool
// keeps from run to run (protocol.Report.Kept) or that jk stores by its digest alone is the tool's own
// state: it compares the report with what it wrote, and would run every test again over a changed one.
// Such a report stays as it is, and a result that holds a secret in one is not stored.
//
// Every other output is the action's product, and is kept as it was made.

const reportMode fs.FileMode = 0o600

// eachReport calls each with the regular files of pa's reports, and whether they are for jk to
// mask, not a tool's own state. A report that is not there has none.
func eachReport(pa *PlannedAction, outs map[string]OutputInfo, each func(o protocol.OutputDecl, masks bool, file string) error) error {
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
		masks := r.Kept == nil && decl.Store != protocol.StoreDigest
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
			return each(decl, masks, f)
		}); err != nil {
			return fmt.Errorf("report %s: %w", r.Output, err)
		}
	}
	return nil
}

// maskReports masks what pa's run reported, and says why the result may not be stored ("" when it may).
// A report that cannot be masked is removed, and the error is the step's.
func (x *Executor) maskReports(pa *PlannedAction, outs map[string]OutputInfo) (unstorable string, err error) {
	err = eachReport(pa, outs, func(o protocol.OutputDecl, masks bool, file string) error {
		if !masks {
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
	err = eachReport(pa, outs, func(_ protocol.OutputDecl, masks bool, file string) error {
		if !masks || !fit {
			return nil
		}
		holds, err := x.holdsSecret(file)
		if err != nil {
			return err
		}
		fit = !holds
		return osfile.OwnerOnly(file)
	})
	return fit, err
}

// createReport opens a report jkd writes itself, its owner's alone before the first byte is in it.
func createReport(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, reportMode)
	if err != nil {
		return nil, err
	}
	if err := osfile.OwnerOnly(path); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// writeReport replaces the report at path with what write writes, its owner's alone from the first byte.
func writeReport(path string, write func(*os.File) error) error {
	return cas.WriteFileFunc(path, reportMode, func(f *os.File) error {
		if err := osfile.OwnerOnly(f.Name()); err != nil {
			return err
		}
		return write(f)
	})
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
		return osfile.OwnerOnly(file)
	}
	in, err := os.Open(file)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeReport(file, func(out *os.File) error {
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
