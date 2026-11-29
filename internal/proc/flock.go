package proc

import "jumpkick.build/jk/internal/cas"

// lockFile takes an exclusive lock on path between processes (cas.LockFile).
func lockFile(path string) (func(), error) { return cas.LockFile(path) }
