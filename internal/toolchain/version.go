package toolchain

import (
	"fmt"
	"strconv"
	"strings"
)

// Version is a toolchain version as its kind spells it: a run of dot-separated numbers, then an
// optional pre-release tag and an optional build part. It covers "25", "25.0.4.1", "25.0.4+7",
// "21.0.5-ea+3", "1.27.3", "1.22rc1" and "v24.21.0". Versions that differ only in trailing zero
// components compare equal ("25" == "25.0.0").
type Version struct {
	raw   string
	nums  []uint64
	pre   string // pre-release tag ("ea", "rc1", "beta.2"); sorts before the release
	qual  string // a qualifier that is not a pre-release ("LTS", "ga"); ordering tie-break only
	build string // after '+'; ordering tie-break
}

// preWords are the tags that mark a pre-release. Anything else after the numbers is a qualifier.
var preWords = []string{"alpha", "beta", "rc", "ea", "pre", "preview", "snapshot", "dev", "nightly", "m", "a", "b"}

// ParseVersion parses a version. A leading "v" is dropped. The text must start with a digit.
func ParseVersion(s string) (Version, error) {
	raw := strings.TrimSpace(s)
	t := raw
	if len(t) > 1 && (t[0] == 'v' || t[0] == 'V') && isDigit(t[1]) {
		t = t[1:]
	}
	if t == "" || !isDigit(t[0]) {
		return Version{}, fmt.Errorf("toolchain: version %q does not start with a number", s)
	}
	v := Version{raw: raw}
	i := 0
	for {
		j := i
		for j < len(t) && isDigit(t[j]) {
			j++
		}
		if j == i {
			break
		}
		n, err := strconv.ParseUint(t[i:j], 10, 64)
		if err != nil {
			return Version{}, fmt.Errorf("toolchain: version %q: %w", s, err)
		}
		v.nums = append(v.nums, n)
		i = j
		if i+1 < len(t) && t[i] == '.' && isDigit(t[i+1]) {
			i++
			continue
		}
		break
	}
	rest := t[i:]
	if k := strings.IndexByte(rest, '+'); k >= 0 {
		v.build = rest[k+1:]
		rest = rest[:k]
	}
	rest = strings.TrimLeft(rest, "-._")
	if rest != "" {
		if isPreTag(rest) {
			v.pre = strings.ToLower(rest)
		} else {
			v.qual = rest
		}
	}
	if strings.ContainsAny(t, " \t\r\n") {
		return Version{}, fmt.Errorf("toolchain: version %q contains white space", s)
	}
	return v, nil
}

// MustVersion parses a version and panics on error. For literals in tests and tables.
func MustVersion(s string) Version {
	v, err := ParseVersion(s)
	if err != nil {
		panic(err)
	}
	return v
}

func isPreTag(s string) bool {
	l := strings.ToLower(s)
	for _, w := range preWords {
		if !strings.HasPrefix(l, w) {
			continue
		}
		tail := l[len(w):]
		// "m" "a" "b" count only when a number follows (M3, b2), so "beta" is not "b"+"eta".
		if len(w) == 1 {
			if tail != "" && isDigit(tail[0]) {
				return true
			}
			continue
		}
		if tail == "" || !isLetter(tail[0]) {
			return true
		}
	}
	return false
}

func isDigit(c byte) bool  { return c >= '0' && c <= '9' }
func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// String is the version as written.
func (v Version) String() string { return v.raw }

// IsZero reports whether v is the zero Version (never parsed).
func (v Version) IsZero() bool { return len(v.nums) == 0 }

// Prerelease reports whether v carries a pre-release tag.
func (v Version) Prerelease() bool { return v.pre != "" }

// Components is the number of numeric components written.
func (v Version) Components() int { return len(v.nums) }

// Num is the i-th numeric component, 0 past the end.
func (v Version) Num(i int) uint64 {
	if i < len(v.nums) {
		return v.nums[i]
	}
	return 0
}

// Level is v cut to its first n numeric components, without tags: the line a request names
// ("25" of 25.0.4.1 when n is 1, "1.27" of 1.27.3 when n is 2).
func (v Version) Level(n int) Version {
	if n <= 0 || n > len(v.nums) {
		n = len(v.nums)
	}
	parts := make([]string, n)
	for i := range n {
		parts[i] = strconv.FormatUint(v.nums[i], 10)
	}
	return Version{raw: strings.Join(parts, "."), nums: append([]uint64(nil), v.nums[:n]...)}
}

// Compare orders versions: numbers, then a release above its pre-releases, then pre-release tags,
// then build and qualifier (natural order). It returns -1, 0 or +1.
func (v Version) Compare(o Version) int {
	if c := v.CompareNums(o); c != 0 {
		return c
	}
	switch {
	case v.pre == "" && o.pre != "":
		return 1
	case v.pre != "" && o.pre == "":
		return -1
	}
	if c := naturalCompare(v.pre, o.pre); c != 0 {
		return c
	}
	if c := naturalCompare(v.build, o.build); c != 0 {
		return c
	}
	return naturalCompare(strings.ToLower(v.qual), strings.ToLower(o.qual))
}

// CompareNums compares the numeric components only, missing components read as 0.
func (v Version) CompareNums(o Version) int {
	n := max(len(v.nums), len(o.nums))
	for i := range n {
		a, b := v.Num(i), o.Num(i)
		if a != b {
			if a < b {
				return -1
			}
			return 1
		}
	}
	return 0
}

// HasPrefix reports whether v's leading components equal every component p writes ("25.0.4.1"
// has prefix "25" and "25.0"; "250" does not have prefix "25").
func (v Version) HasPrefix(p Version) bool {
	for i, n := range p.nums {
		if v.Num(i) != n {
			return false
		}
	}
	if p.pre != "" && p.pre != v.pre {
		return false
	}
	return true
}

// naturalCompare compares strings chunk by chunk, digit runs numerically.
func naturalCompare(a, b string) int {
	for a != "" && b != "" {
		ca, ra := chunk(a)
		cb, rb := chunk(b)
		if ca != cb {
			da, db := isDigit(ca[0]), isDigit(cb[0])
			switch {
			case da && db:
				na, _ := strconv.ParseUint(strings.TrimLeft(ca, "0")+"0", 10, 64)
				nb, _ := strconv.ParseUint(strings.TrimLeft(cb, "0")+"0", 10, 64)
				if na != nb {
					if na < nb {
						return -1
					}
					return 1
				}
			case da:
				return 1 // numbers above words: rc10 > rc.x is moot; 2 > beta
			case db:
				return -1
			default:
				if ca < cb {
					return -1
				}
				return 1
			}
		}
		a, b = ra, rb
	}
	switch {
	case a == "" && b == "":
		return 0
	case a == "":
		return -1
	default:
		return 1
	}
}

func chunk(s string) (string, string) {
	i := 1
	d := isDigit(s[0])
	for i < len(s) && isDigit(s[i]) == d && (d || (s[i] != '.' && s[i] != '-' && s[i] != '_')) {
		i++
	}
	if !d && (s[0] == '.' || s[0] == '-' || s[0] == '_') {
		return s[:1], s[1:]
	}
	return s[:i], s[i:]
}
