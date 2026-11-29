package transport

// CloseInheritedFiles does nothing on Windows: a process inherits only the handles its starter
// listed (os/exec lists stdin, stdout and stderr).
func CloseInheritedFiles() int { return 0 }

func withoutStrays(start func() error) error { return start() }
