package cas

import (
	"os"
	"path/filepath"
)

// WriteFileAtomic writes data to path through a uniquely named sibling that is renamed over
// path, so no concurrent reader, in this process or another, ever sees a partial file. The file
// is created with perm. There is no fsync: a power loss may leave the rename durable and the data
// not, which a caller must recover from by recomputing (a torn record reads as a miss). A file
// that is believed once it exists is written with WriteFileDurable.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	return writeFileAtomic(path, data, perm, false, true, nil)
}

// WriteFileAtomicIf is WriteFileAtomic that asks ok right before the rename, once the new bytes are
// staged: an error from it leaves path as it was and is returned. For a write that must not land
// over what another process wrote meanwhile (ok reads the file again).
func WriteFileAtomicIf(path string, data []byte, perm os.FileMode, ok func() error) error {
	return writeFileAtomic(path, data, perm, false, true, ok)
}

// WriteFileAtomicExisting is WriteFileAtomic into a directory that must still exist: a missing
// one is not made again (the error is fs.ErrNotExist). For a file written after the fact into a
// directory someone may delete meanwhile (a build's output tree, which jk clean removes).
func WriteFileAtomicExisting(path string, data []byte, perm os.FileMode) error {
	return writeFileAtomic(path, data, perm, false, false, nil)
}

// WriteFileDurable is WriteFileAtomic for a commit point: the data is synced before the rename
// and the directory after it, so after a power loss path holds either the old bytes or the new.
// About 2 ms a call; not for files written by the thousand.
func WriteFileDurable(path string, data []byte, perm os.FileMode) error {
	return writeFileAtomic(path, data, perm, true, true, nil)
}

// SyncWritten makes a file WriteFileAtomic wrote durable after the fact: its data, then its
// directory (the rename). With WriteFileAtomic it is WriteFileDurable with the syncs moved off the
// writer's path; until it returns, a power loss may lose the new file as WriteFileAtomic's may.
func SyncWritten(path string) error {
	if err := syncFile(path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}

// StagingPath is a name beside path no other writer uses, for a file StageFile writes and
// CommitStaged renames over path: a writer that must know the name before it exists (to record it,
// so a crash leaves nothing unnamed) asks for it here. IsStagingName knows it.
func StagingPath(path string) string { return stagingName(filepath.Dir(path), "w") }

// StageFile writes data to tmp (StagingPath), which must not exist, with perm. A failure leaves no
// file. It is not synced: SyncFiles does that for a set.
func StageFile(tmp string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = chmodCreated(tmp, perm)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// CommitStaged renames the staged file tmp over path.
func CommitStaged(tmp, path string) error { return replaceFile(tmp, path) }

// ReadFile reads a file that WriteFileAtomic replaces: where a read can meet a replace in
// progress (Windows refuses the open for that moment), it is retried for a bounded time, and the
// read never blocks the next replace.
func ReadFile(path string) ([]byte, error) { return readFile(path) }

func writeFileAtomic(path string, data []byte, perm os.FileMode, durable, mkdir bool, ok func() error) error {
	dir := filepath.Dir(path)
	f, tmp, err := createStagingIn(dir, "w", mkdir)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	if durable && werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = chmodCreated(tmp, perm)
	}
	if werr == nil && ok != nil {
		werr = ok()
	}
	if werr == nil {
		werr = replaceFile(tmp, path)
	}
	if werr != nil {
		os.Remove(tmp)
		return werr
	}
	if durable {
		return syncDir(dir)
	}
	return nil
}

// CanStageIn reports whether a WriteFileAtomic into dir can stage its bytes there: a staging file
// is created in dir and removed again. A file that opens for writing in a directory that takes no
// new file (read-only) is still not one WriteFileAtomic can replace.
func CanStageIn(dir string) error {
	f, tmp, err := createStagingIn(dir, "w", false)
	if err != nil {
		return err
	}
	f.Close()
	return os.Remove(tmp)
}

// IsStagingName reports whether a file name is one this package stages writes under. Sweeps
// that walk trees the store or WriteFileAtomic write into skip such names, or take them as
// leaked temps once they are older than MinAgeForSweep.
func IsStagingName(name string) bool { return isStaging(name) }
