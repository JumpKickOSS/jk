package agents

import (
	"os"
	"testing"
)

// The regeneration locks of this package's tests are kept in a directory of their own, removed
// after them: never in the machine's temporary directory.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "jk-agents-locks-")
	if err != nil {
		panic(err)
	}
	SetLockDir(dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
