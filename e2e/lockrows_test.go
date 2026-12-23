package e2e

import (
	"strings"
	"testing"
)

// What the e2e tests read of the Java pack's section of a jk-lock.toml, as text: its rows
// ([[pack.java.artifact]], plugin, tool, guards) and its members' tables ([pack.java.members.<id>]).

// lockTables splits a lock before each table header, an artifact row's own members table kept
// with its row; joined, they are the text.
func lockTables(text string) []string {
	var out []string
	var b strings.Builder
	for _, line := range strings.SplitAfter(text, "\n") {
		if strings.HasPrefix(line, "[") && strings.TrimSpace(line) != "[pack.java.artifact.members]" {
			out = append(out, b.String())
			b.Reset()
		}
		b.WriteString(line)
	}
	return append(out, b.String())
}

// lockRow is the lock's first table under header holding needle, "" when it has none.
func lockRow(text, header, needle string) string {
	for _, table := range lockTables(text) {
		if strings.HasPrefix(table, header) && strings.Contains(table, needle) {
			return table
		}
	}
	return ""
}

// dropLockRow removes that table from the lock file.
func dropLockRow(t *testing.T, file, header, needle string) {
	t.Helper()
	text := read(t, file)
	row := lockRow(text, header, needle)
	if row == "" {
		t.Fatalf("%s has no %s row holding %q", file, header, needle)
	}
	write(t, file, strings.Replace(text, row, "", 1))
}

// lockSection is what the lock holds for a member: its table and the rows that name it, ""
// when it is not locked.
func lockSection(t *testing.T, text, member string) string {
	t.Helper()
	var b strings.Builder
	for _, table := range lockTables(text) {
		if !strings.HasPrefix(table, "[pack.java.") && !strings.HasPrefix(table, "[[pack.java.") {
			continue
		}
		for _, key := range []string{member, `"` + member + `"`} {
			_, holders, _ := strings.Cut(table, "members")
			if strings.HasPrefix(table, "[pack.java.members."+key+"]") || strings.Contains(holders, "\n"+key+" = [") ||
				strings.HasPrefix(holders, " = [") && strings.Contains(holders, `"`+member+`"`) {
				b.WriteString(table)
				break
			}
		}
	}
	return b.String()
}
