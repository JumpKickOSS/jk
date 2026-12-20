package cas

// testHookLockOpened, when set, runs between the open of a lock file and its lock (TryLockFile,
// LockFile): another process acting on the file in that moment.
var testHookLockOpened func(path string)
