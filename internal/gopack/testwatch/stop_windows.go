package testwatch

import "os"

// quitDumps: Windows has no SIGQUIT; a binary is ended without a dump.
const quitDumps = false

func quit(pid int) error { return kill(pid) }

func kill(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}
