package proc

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PressureBudgetEnv turns on the lease budget that follows memory pressure (JK-1TG12; off by
// default): "1" with the defaults, or a list such as "warn=0.75,critical=0.5,window=10s,
// step=0.05,every=5s,min=0.25" to tune it; "some=1,full=5" cuts at those PSI avg10 percentages
// instead of jkd's warn and critical levels (10, 10). Unset, "0" or anything unreadable: off.
const PressureBudgetEnv = "JK_LEASE_PRESSURE"

// PressureBudget lowers the lease budget the ledger grants new bytes from while the machine's
// memory pressure is up: the squeeze may come from processes the ledger cannot see (an editor, a
// browser, another build). A warning multiplies the budget by Warn, critical pressure by Critical,
// at most once per Window (pressure is a 10 s average; a cut per reading would cut twice for one
// event), never below Min of the configured budget. While pressure is normal Step of the configured
// budget comes back every Every, until it is whole. Only new grants see the cut; nothing held is
// taken back, and the ledger never lowers it below the largest held lease.
type PressureBudget struct {
	Source PressureSource
	Clock  Clock
	// Warn and Critical are the factors a cut multiplies by; Min the least fraction kept.
	Warn, Critical, Min float64
	// Window is the least time between two cuts; Step the fraction added back every Every.
	Window time.Duration
	Step   float64
	Every  time.Duration
	// SomeWarn and FullCritical, when set, are the PSI avg10 percentages this budget cuts at, in
	// place of the levels the rest of jkd reads (10 and 10); the caller wires PSIAt for them.
	SomeWarn, FullCritical float64
	// Log hears each cut and the return to the whole budget.
	Log func(string)

	mu       sync.Mutex
	frac     float64 // 0 before the first read: whole
	lastCut  time.Time
	lastStep time.Time
	level    PressureLevel // the level of the last cut
	cuts     int
}

// ParsePressureBudget reads PressureBudgetEnv's value: nil when off or unreadable.
func ParsePressureBudget(v string) *PressureBudget {
	v = strings.TrimSpace(v)
	if v == "" || v == "0" || v == "off" {
		return nil
	}
	p := &PressureBudget{}
	if v == "1" || v == "on" {
		return p.withDefaults()
	}
	for _, kv := range strings.Split(v, ",") {
		k, val, ok := strings.Cut(strings.TrimSpace(kv), "=")
		if !ok {
			return nil
		}
		var err error
		switch k {
		case "warn":
			p.Warn, err = strconv.ParseFloat(val, 64)
		case "critical":
			p.Critical, err = strconv.ParseFloat(val, 64)
		case "min":
			p.Min, err = strconv.ParseFloat(val, 64)
		case "step":
			p.Step, err = strconv.ParseFloat(val, 64)
		case "window":
			p.Window, err = time.ParseDuration(val)
		case "every":
			p.Every, err = time.ParseDuration(val)
		case "some":
			p.SomeWarn, err = strconv.ParseFloat(val, 64)
		case "full":
			p.FullCritical, err = strconv.ParseFloat(val, 64)
		default:
			return nil
		}
		if err != nil {
			return nil
		}
	}
	return p.withDefaults()
}

func (p *PressureBudget) withDefaults() *PressureBudget {
	fill := func(f *float64, def float64) {
		if *f <= 0 || *f > 1 {
			*f = def
		}
	}
	fill(&p.Warn, 0.75)
	fill(&p.Critical, 0.5)
	fill(&p.Min, 0.25)
	fill(&p.Step, 0.05)
	if p.Window <= 0 {
		p.Window = 10 * time.Second
	}
	if p.Every <= 0 {
		p.Every = 5 * time.Second
	}
	return p
}

// String names the settings, for the daemon's log.
func (p *PressureBudget) String() string {
	at := ""
	if p.SomeWarn > 0 || p.FullCritical > 0 {
		at = fmt.Sprintf("PSI some avg10 >= %g%% warns, full >= %g%% is critical; ", p.SomeWarn, p.FullCritical)
	}
	return at + fmt.Sprintf("warn x%.2f, critical x%.2f, at most once per %s, never under %.0f%%; +%.0f%% every %s while normal",
		p.Warn, p.Critical, p.Window, p.Min*100, p.Step*100, p.Every)
}

// Fraction reads the pressure and moves the fraction of the configured budget the ledger grants
// from: cut on a warning or critical reading (once per window), a step back on a normal one (once
// per Every, the first a full Every after the last cut). configured only names the figures in the
// log.
func (p *PressureBudget) Fraction(configured int64) float64 {
	clock := p.Clock
	if clock == nil {
		clock = SystemClock()
	}
	level := PressureNormal
	if p.Source != nil {
		level = p.Source.Level()
	}
	now := clock.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.frac == 0 {
		p.frac = 1
	}
	var log string
	switch level {
	case PressureWarn, PressureCritical:
		if p.cuts > 0 && now.Sub(p.lastCut) < p.Window {
			break
		}
		factor := p.Warn
		if level == PressureCritical {
			factor = p.Critical
		}
		next := max(p.Min, p.frac*factor)
		if next < p.frac {
			p.frac = next
			p.cuts++
			p.level = level
			log = fmt.Sprintf("memory pressure %s: lease budget cut to %s of %s (%.0f%%)", level,
				FormatBytes(int64(float64(configured)*p.frac)), FormatBytes(configured), p.frac*100)
		}
		p.lastCut = now
	default:
		if p.frac >= 1 || now.Sub(p.lastCut) < p.Every || now.Sub(p.lastStep) < p.Every {
			break
		}
		p.frac = min(1, math.Round((p.frac+p.Step)*1e6)/1e6) // 0.25 + 5 x 0.05 is 0.5, not 0.4999…
		p.lastStep = now
		if p.frac >= 1 {
			log = fmt.Sprintf("memory pressure normal: lease budget back to %s", FormatBytes(configured))
		}
	}
	frac := p.frac
	if log != "" && p.Log != nil {
		p.Log(log)
	}
	return frac
}

// Why says what the last cut was, while the budget is below whole: "cut to 50% by critical memory
// pressure"; "" when whole.
func (p *PressureBudget) Why() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.frac == 0 || p.frac >= 1 {
		return ""
	}
	return fmt.Sprintf("cut to %.0f%% by %s memory pressure", p.frac*100, p.level)
}
