package cas

// testHookLockOpened, when set, runs between TryLockFile's open of the lock file and its lock:
// another process acting on the file in that moment.
var testHookLockOpened func(path string)
