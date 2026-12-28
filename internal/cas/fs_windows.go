//go:build windows

package cas

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"time"

	"golang.org/x/sys/windows"

	"jumpkick.build/jk/internal/osfile"
)

// blobMode leaves the read-only attribute off: on Windows it would make a blob refuse both
// deletion and a rename over it, and owner-only there is an ACL question this package does not
// answer (see the package doc).
const blobMode os.FileMode = 0o600

// linksAllowed: without a read-only guard a hard link would let a write reach the blob.
const linksAllowed = false

// chmodCreated gives a file this package just created (0600, or perm) the mode perm. Windows keeps
// one bit of a mode, the read-only attribute, and a file created writable is not read-only, so
// only a mode without the owner's write bit has anything to set: os.Chmod would otherwise open
// the file twice (to read its attributes, then to write them) and change nothing.
func chmodCreated(path string, perm os.FileMode) error {
	if perm&0o200 != 0 {
		return nil
	}
	return os.Chmod(path, perm)
}

func tightenDir(string) error { return nil }

func removeFile(path string) error {
	err := os.Remove(path)
	if err != nil && errors.Is(err, fs.ErrPermission) {
		// A read-only attribute someone else set; clear it and try once more.
		if os.Chmod(path, 0o600) == nil {
			return os.Remove(path)
		}
	}
	return err
}

// replaceFile renames src over dst. Windows refuses the replace while a handle opened without
// sharing delete holds dst open, which a concurrent reader may do briefly, so a refused replace
// is retried for a bounded time.
func replaceFile(src, dst string) error {
	delay := time.Millisecond
	var err error
	for attempt := 0; attempt < 12; attempt++ {
		// POSIX semantics: a reader holding dst open through osfile does not block the replace.
		if err = osfile.Rename(src, dst); err == nil || !transientWindowsLock(err) {
			break
		}
		time.Sleep(delay)
		if delay < 64*time.Millisecond {
			delay *= 2
		}
	}
	return osfile.Refused(dst, err)
}

func transientWindowsLock(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

// syncDir does nothing: Windows has no handle to sync a directory through, and NTFS journals
// the rename itself.
func syncDir(string) error { return nil }

// syncFile syncs the file at path: FlushFileBuffers needs a handle with write access, which a
// read-only handle is not ("Access is denied"). A file with the read-only attribute cannot be
// opened for writing; its data was flushed by whoever last wrote it, so it is skipped. The handle
// shares delete (osfile): SyncWritten runs after the writer has moved on, and a handle without it
// made a removal meanwhile fail (the journal's pruning of a run whose record was being synced:
// "being used by another process").
func syncFile(path string) error {
	f, err := openForSync(path)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return nil
		}
		return err
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func openForSync(path string) (*os.File, error) { return osfile.OpenFile(path, os.O_RDWR, 0) }

// readFile opens path sharing delete (osfile), so a writer's rename over it goes through, and
// retries an open refused while a replace is in progress.
func readFile(path string) ([]byte, error) {
	delay := time.Millisecond
	for attempt := 0; ; attempt++ {
		f, err := osfile.Open(path)
		if err == nil {
			data, rerr := io.ReadAll(f)
			f.Close()
			return data, rerr
		}
		if attempt == 11 || !transientWindowsLock(err) {
			return nil, err
		}
		time.Sleep(delay)
		if delay < 64*time.Millisecond {
			delay *= 2
		}
	}
}
