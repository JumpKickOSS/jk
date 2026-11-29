package service

import (
	"errors"
	"path/filepath"
)

// defaultDir is where the manager reads a user's units from (systemd, launchd), or where this
// package keeps the task definitions it registered (Task Scheduler keeps its own copy).
func defaultDir(manager string, getenv func(string) string) (string, error) {
	home := getenv("HOME")
	switch manager {
	case Systemd:
		if x := getenv("XDG_CONFIG_HOME"); x != "" && filepath.IsAbs(x) {
			return filepath.Join(x, "systemd", "user"), nil
		}
		if home == "" {
			return "", errors.New("service: no HOME for the systemd user directory")
		}
		return filepath.Join(home, ".config", "systemd", "user"), nil
	case Launchd:
		if home == "" {
			return "", errors.New("service: no HOME for ~/Library/LaunchAgents")
		}
		return filepath.Join(home, "Library", "LaunchAgents"), nil
	case TaskScheduler:
		if l := getenv("LOCALAPPDATA"); l != "" {
			return filepath.Join(l, "JumpKick", "services"), nil
		}
		if p := getenv("USERPROFILE"); p != "" {
			return filepath.Join(p, "AppData", "Local", "JumpKick", "services"), nil
		}
		return "", errors.New("service: no LOCALAPPDATA for the task definitions")
	}
	return "", ErrUnsupported
}
