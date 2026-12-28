package sqlpack

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Migration tools whose layouts are recognised with no configuration.
const (
	ToolFlyway        = "flyway"
	ToolGolangMigrate = "golang-migrate"
	ToolPrisma        = "prisma"
	ToolPlain         = "plain" // ordered .sql files, or a lone schema.sql / structure.sql
)

// A Layout is one set of schema files and the order they apply in.
type Layout struct {
	// Tool is the migration tool the layout is recognised as (ToolFlyway, …).
	Tool string
	// Dir is the directory holding the files ("" the root).
	Dir string
	// Files are the files that build the schema, in the order they apply.
	Files []string
	// Undo are the files that undo a migration (golang-migrate's .down.sql, Flyway's U…):
	// not applied.
	Undo []string
}

var (
	flywayRE   = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^([VUR])(\d+(?:[._]\d+)*)?__.+\.sql$`) })
	migrateRE  = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^(\d+)_.+\.(up|down)\.sql$`) })
	prismaRE   = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?:^|/)migrations/([^/]+)/migration\.sql$`) })
	numberedRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^(\d+)`) })
)

// Undoes reports whether the SQL file at p undoes a migration (golang-migrate's
// <n>_<name>.down.sql, Flyway's U<version>__<desc>.sql): its statements are not part of the schema.
func Undoes(p string) bool {
	b := path.Base(p)
	if m := migrateRE().FindStringSubmatch(b); m != nil {
		return m[2] == "down"
	}
	m := flywayRE().FindStringSubmatch(b)
	return m != nil && m[1] == "U" && m[2] != ""
}

// repeats reports whether the file at p is a migration run again whenever its text changes (Flyway's
// R__<desc>.sql): what it names has to stand now.
func repeats(p string) bool {
	m := flywayRE().FindStringSubmatch(path.Base(p))
	return m != nil && m[1] == "R" && m[2] == ""
}

// Layouts finds the schema layouts among a workspace's slash-separated relative paths: per
// directory, Flyway's V<version>__<desc>.sql (then R__ repeatables by name), golang-migrate's
// <n>_<name>.up.sql, Prisma's migrations/<ts>_<name>/migration.sql, else the directory's .sql
// files in natural order (001_init.sql before 010_more.sql). Migration tools' layouts come
// first, then plain ones by file count, most first.
func Layouts(paths []string) []Layout {
	byDir := map[string][]string{}
	prisma := map[string][]string{}
	for _, p := range paths {
		if !strings.HasSuffix(strings.ToLower(p), ".sql") {
			continue
		}
		if m := prismaRE().FindStringIndex(p); m != nil {
			root := path.Dir(path.Dir(p))
			prisma[root] = append(prisma[root], p)
			continue
		}
		d := path.Dir(p)
		if d == "." {
			d = ""
		}
		byDir[d] = append(byDir[d], p)
	}
	var out []Layout
	for root, files := range prisma {
		slices.Sort(files) // <timestamp>_<name>/ directories sort by time
		out = append(out, Layout{Tool: ToolPrisma, Dir: root, Files: files})
	}
	for d, files := range byDir {
		out = append(out, dirLayout(d, files))
	}
	rank := func(l Layout) int {
		if l.Tool == ToolPlain {
			return 1
		}
		return 0
	}
	slices.SortFunc(out, func(a, b Layout) int {
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		if len(a.Files) != len(b.Files) {
			return len(b.Files) - len(a.Files)
		}
		return strings.Compare(a.Dir, b.Dir)
	})
	return out
}

func dirLayout(dir string, files []string) Layout {
	var fly, flyR, flyU, up, down, rest []string
	for _, f := range files {
		b := path.Base(f)
		if m := flywayRE().FindStringSubmatch(b); m != nil {
			switch {
			case m[1] == "V" && m[2] != "":
				fly = append(fly, f)
				continue
			case m[1] == "R" && m[2] == "":
				flyR = append(flyR, f)
				continue
			case m[1] == "U" && m[2] != "":
				flyU = append(flyU, f)
				continue
			}
		}
		if m := migrateRE().FindStringSubmatch(b); m != nil {
			if m[2] == "up" {
				up = append(up, f)
			} else {
				down = append(down, f)
			}
			continue
		}
		rest = append(rest, f)
	}
	switch {
	case len(fly) > 0 && len(fly) >= len(up):
		slices.SortStableFunc(fly, func(a, b string) int { return compareVersions(flywayVersion(a), flywayVersion(b)) })
		slices.Sort(flyR)
		return Layout{Tool: ToolFlyway, Dir: dir, Files: append(fly, flyR...), Undo: flyU}
	case len(up) > 0:
		slices.SortStableFunc(up, func(a, b string) int { return compareVersions(leadingNumber(a), leadingNumber(b)) })
		slices.Sort(down)
		return Layout{Tool: ToolGolangMigrate, Dir: dir, Files: up, Undo: down}
	}
	slices.SortFunc(rest, naturalCompare)
	return Layout{Tool: ToolPlain, Dir: dir, Files: rest}
}

// flywayVersion is V1_2__x.sql's version as numbers: [1 2].
func flywayVersion(p string) []int {
	m := flywayRE().FindStringSubmatch(path.Base(p))
	if m == nil {
		return nil
	}
	var out []int
	for _, part := range strings.FieldsFunc(m[2], func(r rune) bool { return r == '.' || r == '_' }) {
		n, _ := strconv.Atoi(part)
		out = append(out, n)
	}
	return out
}

func leadingNumber(p string) []int {
	m := numberedRE().FindString(path.Base(p))
	n, _ := strconv.Atoi(m)
	return []int{n}
}

// compareVersions compares dotted versions numerically: 1.10 after 1.9, 1 before 1.0.1.
func compareVersions(a, b []int) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] - b[i]
		}
	}
	return len(a) - len(b)
}

// naturalCompare orders names with their digit runs compared as numbers.
func naturalCompare(a, b string) int {
	a, b = path.Base(a), path.Base(b)
	for a != "" && b != "" {
		da, db := digitRun(a), digitRun(b)
		if da > 0 && db > 0 {
			// Numbers compare by their digits without leading zeros: length, then text.
			na, nb := strings.TrimLeft(a[:da], "0"), strings.TrimLeft(b[:db], "0")
			if c := len(na) - len(nb); c != 0 {
				return c
			}
			if c := strings.Compare(na, nb); c != 0 {
				return c
			}
			a, b = a[da:], b[db:]
			continue
		}
		if a[0] != b[0] {
			return int(a[0]) - int(b[0])
		}
		a, b = a[1:], b[1:]
	}
	return len(a) - len(b)
}

func digitRun(s string) int {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return i
}

// Order is the place of the SQL file at p in the series of migrations its directory holds, as
// the graph keeps it ([graph.File.Order]: "<series>\x00<place>"); "" for a file in no series. A
// series is a directory of migrations: Flyway's V<version>__ files by version then its R__
// repeatables by name, golang-migrate's <n>_<name>.up.sql by number, Prisma's
// migrations/<ts>_<name>/migration.sql by directory, and files whose names start with a number
// (001_init.sql, 20240101T1200_x.sql) in natural order. A file that undoes a migration, and a
// file with no number (schema.sql, drop.sql: a teardown beside a schema must not end it), is in
// none: what it defines always stands, and what it drops ends nothing.
func Order(p string) string {
	if Undoes(p) {
		return ""
	}
	if m := prismaRE().FindStringSubmatch(p); m != nil {
		return path.Dir(path.Dir(p)) + "\x00" + m[1]
	}
	dir, b := path.Dir(p), path.Base(p)
	if m := flywayRE().FindStringSubmatch(b); m != nil {
		switch {
		case m[1] == "V" && m[2] != "":
			return dir + "\x00" + "0" + versionKey(flywayVersion(p))
		case m[1] == "R" && m[2] == "":
			return dir + "\x00" + "1" + b
		}
		return ""
	}
	if m := migrateRE().FindStringSubmatch(b); m != nil {
		return dir + "\x00" + "0" + versionKey(leadingNumber(p))
	}
	if numberedRE().MatchString(b) {
		return dir + "\x00" + "0" + naturalKey(b)
	}
	return ""
}

// versionKey writes a dotted version so versions compare as strings in compareVersions' order.
func versionKey(v []int) string {
	parts := make([]string, len(v))
	for i, n := range v {
		parts[i] = padDigits(strconv.Itoa(n))
	}
	return strings.Join(parts, ".")
}

// naturalKey writes a name so names compare as strings in naturalCompare's order.
func naturalKey(name string) string {
	var b strings.Builder
	for name != "" {
		if n := digitRun(name); n > 0 {
			b.WriteString(padDigits(strings.TrimLeft(name[:n], "0")))
			name = name[n:]
			continue
		}
		b.WriteByte(name[0])
		name = name[1:]
	}
	return b.String()
}

// padDigits left-pads a run of digits to 20, so numbers below 10^20 compare as strings.
func padDigits(d string) string {
	if len(d) >= 20 {
		return d
	}
	return strings.Repeat("0", 20-len(d)) + d
}
