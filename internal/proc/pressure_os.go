package proc

import (
	"path/filepath"
	"runtime"
)

func readPressure() PressureLevel { return readPressureAt(psiSomeWarn, psiFullCritical) }

// readPressureAt is readPressure with other thresholds for a warning and critical pressure.
func readPressureAt(someWarn, fullCritical float64) PressureLevel {
	switch runtime.GOOS {
	case "linux":
		var files []string
		if own := ownCgroup("/"); own != "" {
			files = append(files, filepath.Join(own, "memory.pressure"))
		}
		files = append(files, "/proc/pressure/memory")
		for _, p := range files {
			if text, ok := readText(p); ok {
				return psiLevelAt(text, someWarn, fullCritical)
			}
		}
	case "darwin":
		if v, ok := darwinPressure(); ok {
			return macPressureLevel(v)
		}
	}
	return PressureNormal
}
