package proc

import (
	"strconv"
	"strings"
)

// PressureLevel is the host's memory pressure. The lease ledger sees only this daemon's workers;
// pressure sees the editor and the browser too.
type PressureLevel int

// Pressure levels.
const (
	PressureNormal PressureLevel = iota
	PressureWarn
	PressureCritical
)

func (l PressureLevel) String() string {
	switch l {
	case PressureWarn:
		return "warn"
	case PressureCritical:
		return "critical"
	default:
		return "normal"
	}
}

// PressureSource reads the host's memory pressure; LivePressure is the live one.
type PressureSource interface {
	Level() PressureLevel
}

// LivePressure reads this host: Linux pressure stall information (this process's cgroup, else the
// host), macOS kern.memorystatus_vm_pressure_level, normal elsewhere.
type LivePressure struct{}

// Level implements PressureSource.
func (LivePressure) Level() PressureLevel { return readPressure() }

// Pressure stall thresholds over the last 10 s.
const (
	psiSomeWarn     = 10.0
	psiFullCritical = 10.0
)

// psiLevel reads a pressure stall file: "some avg10" of 10% or more is a warning, "full avg10" of
// 10% or more is critical.
func psiLevel(text string) PressureLevel { return psiLevelAt(text, psiSomeWarn, psiFullCritical) }

// PSIAt reads the live pressure as LivePressure does, with its own thresholds: some avg10 at or
// past SomeWarn is a warning, full avg10 at or past FullCritical critical (macOS as LivePressure).
type PSIAt struct{ SomeWarn, FullCritical float64 }

// Level implements PressureSource.
func (p PSIAt) Level() PressureLevel { return readPressureAt(p.SomeWarn, p.FullCritical) }

func psiLevelAt(text string, someWarn, fullCritical float64) PressureLevel {
	var some, full float64
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		v, ok := strings.CutPrefix(f[1], "avg10=")
		if !ok {
			continue
		}
		avg, err := strconv.ParseFloat(v, 64)
		if err != nil {
			continue
		}
		switch f[0] {
		case "some":
			some = avg
		case "full":
			full = avg
		}
	}
	switch {
	case full >= fullCritical:
		return PressureCritical
	case some >= someWarn:
		return PressureWarn
	default:
		return PressureNormal
	}
}

// macPressureLevel maps kern.memorystatus_vm_pressure_level: 1 normal, 2 warn, 4 critical.
func macPressureLevel(kernel uint32) PressureLevel {
	switch kernel {
	case 2:
		return PressureWarn
	case 4:
		return PressureCritical
	default:
		return PressureNormal
	}
}
