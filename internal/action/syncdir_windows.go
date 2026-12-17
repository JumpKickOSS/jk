package action

// syncDir is nothing on Windows: a directory cannot be opened to sync, and NTFS journals the
// rename that replaceFile makes after syncing the file.
func syncDir(string) error { return nil }
