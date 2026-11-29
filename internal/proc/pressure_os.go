package proc

import (
	"path/filepath"
	"runtime"
)

func readPressure() PressureLevel {
	switch runtime.GOOS {
	case "linux":
		var files []string
		if own := ownCgroup("/"); own != "" {
			files = append(files, filepath.Join(own, "memory.pressure"))
		}
		files = append(files, "/proc/pressure/memory")
		for _, p := range files {
			if text, ok := readText(p); ok {
				return psiLevel(text)
			}
		}
	case "darwin":
		if v, ok := darwinPressure(); ok {
			return macPressureLevel(v)
		}
	}
	return PressureNormal
}
