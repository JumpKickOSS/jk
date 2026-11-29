package cas

import (
	"io/fs"
	"path/filepath"
)

// SyncTree makes every file under root durable before root is renamed into a name that is
// believed once it exists (a toolchain install). On Linux one syncfs flushes the filesystem;
// elsewhere each regular file is synced, and its directory.
func SyncTree(root string) error {
	if ok, err := syncFS(root); ok {
		return err
	}
	return filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !e.Type().IsRegular() && !e.IsDir() {
			return nil
		}
		if e.IsDir() {
			return syncDir(p)
		}
		return syncFile(p)
	})
}
