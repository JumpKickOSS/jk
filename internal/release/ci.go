package release

import "strings"

// CISet reports whether the environment says this is a CI run, and CI's value: CI set to anything
// but empty, 0 or false (in any case). The background update counts it as its off switch; the
// project form's Frozen counts it as no implicit write.
func CISet(getenv func(string) string) (string, bool) {
	v := strings.TrimSpace(getenv("CI"))
	switch strings.ToLower(v) {
	case "", "0", "false":
		return v, false
	}
	return v, true
}
