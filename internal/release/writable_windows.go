package release

// canWrite is nil on Windows: a directory's read-only attribute does not stop new files there, and
// its ACL is answered only by trying. A home that cannot be written fails at the update's first
// write, which the check records.
func canWrite(dir string) error { return nil }
