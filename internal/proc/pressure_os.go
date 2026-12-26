package proc

import (
	"path/filepath"
	"runtime"
)

func readPressure() PressureLevel {
	switch runtime.GOOS {
	case "linux":
		return linuxPressure("/")
	case "darwin":
		if v, ok := darwinPressure(); ok {
			return macPressureLevel(v)
		}
	}
	return PressureNormal
}

// linuxPressure is the worst level the pressure files of root name: the host's, this process's
// cgroup's and those above it, and the workers' group's. No one of them speaks for the rest: once
// containment moved this process into a group of its own (installContainment) that group sees
// neither the workers nor the host, and a stall behind a group's limit is a small share of the
// host's figure.
func linuxPressure(root string) PressureLevel {
	files := []string{filepath.Join(root, "proc", "pressure", "memory")}
	if own := ownCgroup(root); own != "" {
		groups := groupsUp(own, filepath.Join(root, "sys", "fs", "cgroup"))
		home := own
		if filepath.Base(own) == daemonGroup {
			home = filepath.Dir(own)
		}
		for _, g := range append(groups, filepath.Join(home, workersGroup)) {
			files = append(files, filepath.Join(g, "memory.pressure"))
		}
	}
	worst := PressureNormal
	for _, p := range files {
		if text, ok := readText(p); ok {
			worst = max(worst, psiLevel(text))
		}
	}
	return worst
}
