package cas

import (
	"io/fs"
	"path/filepath"
)

// walkLimit is the most entries (files and directories) a tree may hold and still be synced one
// by one where the system has a call that flushes the whole filesystem. One fsync costs a few
// milliseconds; a syncfs costs tens to hundreds, growing with every process's dirty data. On
// btrfs under load (2026-12-09) a 10-entry tree synced in about 40 ms one by one against about
// 120 ms (30 to 580) by syncfs, a 34-entry tree in 150 ms against 70 ms, a JDK (487 entries) in
// 0.6 to 1.2 s against 0.5 to 2.7 s, and a Go distribution (17,000 entries) in 13 to 30 s
// against 0.3 to 0.6 s.
const walkLimit = 16

// SyncTree makes every file under root durable before root is renamed into a name that is
// believed once it exists (a toolchain install). A small tree is synced file by file, with its
// directories; a larger one by one syncfs where the system has it (Linux).
func SyncTree(root string) error {
	return treeSyncer{limit: walkLimit, whole: syncFS, file: syncFile, dir: syncDir}.sync(root)
}

// SyncFiles makes files, all on root's filesystem, durable: a few one by one, more by one syncfs
// where the system has it.
func SyncFiles(root string, files []string) error {
	if len(files) > walkLimit {
		if ok, err := syncFS(root); ok {
			return err
		}
	}
	for _, f := range files {
		if err := syncFile(f); err != nil {
			return err
		}
	}
	return nil
}

// treeSyncer is SyncTree with its system calls replaceable.
type treeSyncer struct {
	limit int
	// whole flushes the filesystem holding a path; ok is false where there is no such call.
	whole     func(path string) (ok bool, err error)
	file, dir func(path string) error
}

func (s treeSyncer) sync(root string) error {
	n := 0
	err := filepath.WalkDir(root, func(_ string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if n++; n > s.limit {
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return err
	}
	if n > s.limit {
		if ok, err := s.whole(root); ok {
			return err
		}
	}
	return filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case e.IsDir():
			return s.dir(p)
		case e.Type().IsRegular():
			return s.file(p)
		}
		return nil
	})
}
