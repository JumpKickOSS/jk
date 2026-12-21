package pipeline

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// The cache limit (docs/design/cache-limit.md): one number bounds everything in the jk home that
// jk can rebuild or download again (the store, the action records, the go command's index, the
// laid-down packages, the planning files, the graphs, the toolchains), so "jk keeps at most X of
// cache" is true. The windows (30 days unused, heavy outputs 12 hours, …) still run first; the
// limit takes what is left, cheapest to lose per byte first.
const (
	// The default is limitShare of the volume holding the home, within limitFloor and
	// limitCeiling: 2% of a 256 GB disk is 4.8 GiB, of 500 GB 9.3 GiB, of 1 TB and more 16 GiB.
	limitShare   = 0.02
	limitFloor   = 4 << 30
	limitCeiling = 16 << 30

	// overLimit: a pass is due at the next idle boundary once the running estimate is this far
	// over the limit (a quarter), not only once a day.
	overLimitNum, overLimitDen = 5, 4

	// The volume is low when its free space is under lowShare of it, at least lowFloor and at
	// most lowCap: 2 GiB on a disk under 40 GiB, 5% up to 200 GiB, 10 GiB above.
	lowShare = 0.05
	lowFloor = 2 << 30
	lowCap   = 10 << 30
	// After a pass for low space no other runs for lowQuiet unless free space fell by lowFurther
	// since it.
	lowQuiet   = time.Hour
	lowFurther = 1 << 30

	// MaxCacheSizeEnv sets the limit in GiB (fractions allowed), over [cache] max-size-gb.
	MaxCacheSizeEnv = "JK_MAX_CACHE_SIZE_GB"
)

// Where a limit came from (CacheLimit.Source).
const (
	LimitFromEnv    = "env"
	LimitFromConfig = "config"
	LimitFromVolume = "volume"
	LimitFromFloor  = "floor"
)

// CacheLimit is the limit on the home's cache and where it came from.
type CacheLimit struct {
	Bytes int64
	// Source is LimitFromEnv, LimitFromConfig, LimitFromVolume or LimitFromFloor; From says it
	// in words ("2% of the 465.8 GiB volume holding the jk home").
	Source, From string
}

// ReadCacheLimit is the limit: JK_MAX_CACHE_SIZE_GB, else [cache] max-size-gb in
// <home>/config.toml, else 2% of the volume (vol, volErr: what reading it gave) within 4 and 16
// GiB, else 4 GiB when the volume could not be read. A setting that is not a positive number
// is ignored, and said in the error.
func ReadCacheLimit(home string, getenv func(string) string, vol osfile.Space, volErr error) (CacheLimit, error) {
	var problems []string
	if v := strings.TrimSpace(getenv(MaxCacheSizeEnv)); v != "" {
		if b, ok := gibBytes(v); ok {
			return CacheLimit{Bytes: b, Source: LimitFromEnv, From: MaxCacheSizeEnv + "=" + v}, nil
		}
		problems = append(problems, fmt.Sprintf("%s=%s is not a positive number of GiB; ignored", MaxCacheSizeEnv, v))
	}
	var file struct {
		Cache struct {
			MaxSizeGB any `toml:"max-size-gb"`
		} `toml:"cache"`
	}
	if b, err := os.ReadFile(filepath.Join(home, "config.toml")); err == nil && toml.Unmarshal(b, &file) == nil && file.Cache.MaxSizeGB != nil {
		raw := fmt.Sprint(file.Cache.MaxSizeGB)
		if _, isString := file.Cache.MaxSizeGB.(string); !isString {
			if b, ok := gibBytes(raw); ok {
				return CacheLimit{Bytes: b, Source: LimitFromConfig, From: "[cache] max-size-gb = " + raw + " in config.toml"}, joinProblems(problems)
			}
		}
		problems = append(problems, fmt.Sprintf("[cache] max-size-gb = %q in config.toml is not a positive number of GiB; ignored", raw))
	}
	if volErr != nil || vol.Total <= 0 {
		why := "its size is unknown"
		if volErr != nil {
			why = volErr.Error()
		}
		return CacheLimit{Bytes: limitFloor, Source: LimitFromFloor,
			From: "the 4 GiB floor: the volume holding the jk home could not be read (" + why + ")"}, joinProblems(problems)
	}
	b := min(max(int64(float64(vol.Total)*limitShare), limitFloor), limitCeiling)
	return CacheLimit{Bytes: b, Source: LimitFromVolume,
		From: "2% of the " + humanBytes(vol.Total) + " volume holding the jk home, within 4–16 GiB"}, joinProblems(problems)
}

func gibBytes(v string) (int64, bool) {
	gb, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || !(gb > 0) || math.IsInf(gb, 1) || gb*(1<<30) >= math.MaxInt64 {
		return 0, false
	}
	return max(int64(gb*(1<<30)), 1), true
}

func joinProblems(ps []string) error {
	if len(ps) == 0 {
		return nil
	}
	return fmt.Errorf("%s", strings.Join(ps, "; "))
}

// LowSpaceLine is the free space under which the volume holding the home is low:
// max(2 GiB, min(10 GiB, 5% of the volume)).
func LowSpaceLine(total int64) int64 {
	return max(lowFloor, min(lowCap, int64(float64(total)*lowShare)))
}

// lowSpace reports whether s, read without error, is low.
func lowSpace(s osfile.Space, err error) bool {
	return err == nil && s.Total > 0 && s.Free < LowSpaceLine(s.Total)
}

// Why a retention pass ran.
const (
	passAsked = "asked"     // jk cache clean
	passDaily = "daily"     // PruneEvery since the last
	passSize  = "size"      // the running estimate passed the limit by a quarter
	passLow   = "low-space" // the volume is low
)

// lastPass is what the last retention pass did, kept in <home>/cache/.last-pruned: the clock of
// the daily pass, the base of the running estimate and the low-space quiet.
type lastPass struct {
	At          time.Time            `json:"at"`
	TookMs      int64                `json:"tookMs"`
	Why         string               `json:"why"`
	CacheBytes  int64                `json:"cacheBytes"` // what the cache held after it
	FreedBytes  int64                `json:"freedBytes"`
	LimitBytes  int64                `json:"limitBytes"`
	TargetBytes int64                `json:"targetBytes"`
	Tiers       []protocol.CacheTier `json:"tiers,omitempty"`
	// LowAt and LowFree are the last pass made with the volume low, and the free space after it.
	LowAt   time.Time `json:"lowAt,omitzero"`
	LowFree int64     `json:"lowFree,omitempty"`
}

// readLastPass reads the record; a missing or unreadable one is no pass at all.
func readLastPass(path string) lastPass {
	var lp lastPass
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &lp) != nil {
		return lastPass{}
	}
	return lp
}

func writeLastPass(path string, lp lastPass) error {
	b, err := json.Marshal(lp)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

// passInputs is what decides whether a pass is due at an idle boundary.
type passInputs struct {
	Now      time.Time
	Last     lastPass
	Limit    int64
	Estimate int64 // the last pass's figure and what was written since
	Space    osfile.Space
	SpaceErr error
}

// passDue says why a retention pass is due ("" for none), and its target: the limit, or half of
// it while the volume is low.
func passDue(in passInputs) (why string, target int64) {
	target = in.Limit
	low := lowSpace(in.Space, in.SpaceErr)
	if low {
		target = in.Limit / 2
	}
	if low && in.Estimate > target {
		quiet := !in.Last.LowAt.IsZero() && in.Now.Sub(in.Last.LowAt) < lowQuiet && in.Now.After(in.Last.LowAt)
		if !quiet || in.Space.Free < in.Last.LowFree-lowFurther {
			return passLow, target
		}
	}
	if in.Last.At.IsZero() || in.Now.Sub(in.Last.At) >= PruneEvery || in.Now.Before(in.Last.At) {
		return passDaily, target
	}
	if in.Estimate > in.Limit/overLimitDen*overLimitNum {
		return passSize, target
	}
	return "", target
}
