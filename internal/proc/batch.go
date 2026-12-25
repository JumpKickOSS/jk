package proc

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"unicode"
)

// Batch files. Windows runs a .bat or .cmd file through its command interpreter, cmd.exe, which
// reads its command line by rules of its own: a double quote toggles a quoted state, and outside
// it ^ & | < > ( ) are operators; % expands variables inside quotes as well as outside; and
// `cmd /c "<script>" "<arg>"` strips the first and last quote of the whole line. Go joins
// arguments by the C runtime's rules (CommandLineToArgvW), which cmd.exe does not follow, so an
// argument with a space or a quote reaches the batch file split, and one with & or | can run a
// second command. Command, CommandContext and Start therefore run a batch file as the
// interpreter itself, with a command line BatchCommandLine builds by cmd.exe's rules.
//
// The batch file reads its arguments as cmd.exe split them (%1, %2, ... keep their quotes), and
// one that forwards them (%*) hands the same text to the program it runs, which splits it by the
// C runtime's rules again. The line is built so that both readings agree: every argument that
// holds anything but letters, digits and # $ * + - . / : ? @ \ _ is quoted, a quote inside is
// doubled (cmd.exe's state stays quoted across "", and the C runtime reads "" inside quotes as
// one quote), backslashes are doubled only before a quote, and % is defused. Nothing in an
// argument is ever outside cmd.exe's quoted state when it matters, so no argument can end the
// command, start another or redirect a stream, whether cmd.exe reads it once (the /c line) or
// twice (the batch file's own %* line).
//
// Some arguments cannot be passed at all: cmd.exe ends a command at a line break, so a carriage
// return, a line feed or a NUL in an argument is refused with a BatchArgError naming it, and the
// batch file does not run.

// IsBatch reports whether path names a batch file: its extension is .bat or .cmd in any case,
// read as Windows reads a file name (trailing dots and spaces dropped, the ::$DATA stream suffix
// ignored). It reads either separator, so it answers alike on every platform.
func IsBatch(path string) bool {
	p := strings.ToLower(path)
	p = strings.TrimSuffix(p, "::$data")
	p = strings.TrimRight(p, ". ")
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		p = p[i+1:]
	}
	return strings.HasSuffix(p, ".bat") || strings.HasSuffix(p, ".cmd")
}

// BatchArgError is an argument that cannot be passed to a batch file safely. Index 0 is the
// batch file's own path.
type BatchArgError struct {
	Script string
	Index  int
	Arg    string
	Reason string
}

func (e *BatchArgError) Error() string {
	if e.Index == 0 {
		return fmt.Sprintf("cannot run the batch file %q: its path %s", e.Script, e.Reason)
	}
	return fmt.Sprintf("cannot pass argument %d (%q) to the batch file %s: it %s", e.Index, e.Arg, e.Script, e.Reason)
}

// BatchCommandLine is the command line that has the command interpreter interp run the batch
// file script with args, each received as given (see the package's notes on batch files):
//
//	"<interp>" /d /e:on /v:off /s /c ""<script>" <arg> <arg> ..."
//
// /d skips the interpreter's AutoRun commands, /e:on turns the extensions on that the % defusing
// needs, /v:off keeps ! literal, and /s /c strips exactly the outer pair of quotes and runs the
// rest. It is a pure function of its inputs, so it is tested on every platform.
func BatchCommandLine(interp, script string, args []string) (string, error) {
	switch {
	case strings.ContainsAny(script, "\"\r\n\x00"):
		return "", &BatchArgError{Script: script, Reason: "holds a quote, a line break or a NUL, which no Windows file name has"}
	case strings.HasSuffix(script, `\`) || strings.HasSuffix(script, "/"):
		return "", &BatchArgError{Script: script, Reason: "ends in a separator, so it names no file"}
	}
	var b strings.Builder
	b.WriteByte('"')
	b.WriteString(interp)
	b.WriteString(`" /d /e:on /v:off /s /c ""`)
	appendPercentSafe(&b, script)
	b.WriteByte('"')
	for i, a := range args {
		if strings.ContainsAny(a, "\r\n\x00") {
			return "", &BatchArgError{Script: script, Index: i + 1, Arg: a,
				Reason: "holds a line break or a NUL, and cmd.exe ends a command there"}
		}
		b.WriteByte(' ')
		appendBatchArg(&b, a, true)
	}
	b.WriteByte('"')
	return b.String(), nil
}

// batchSafe are the ASCII characters an argument may hold and stay unquoted: none is special to
// cmd.exe or to the C runtime's splitting.
const batchSafe = `#$*+-./:?@\_`

// appendBatchArg writes one argument as cmd.exe and then the C runtime read it back unchanged.
// With defuse false, % is written as is: what cmd.exe leaves of the argument after expanding
// variables, which is what a batch file sees in %1.
func appendBatchArg(b *strings.Builder, a string, defuse bool) {
	quote := a == "" || strings.HasSuffix(a, `\`)
	for _, r := range a {
		if r < unicode.MaxASCII && !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(batchSafe, r)) ||
			unicode.IsControl(r) {
			quote = true
			break
		}
	}
	if quote {
		b.WriteByte('"')
	}
	slashes := 0
	for _, r := range a {
		switch r {
		case '\\':
			slashes++
			b.WriteRune(r)
			continue
		case '"':
			// Backslashes before a quote are doubled, and the quote is doubled: inside quotes
			// the C runtime reads "" as one quote, and cmd.exe's quoted state survives it.
			b.WriteString(strings.Repeat(`\`, slashes))
			b.WriteString(`""`)
		case '%':
			if defuse {
				writePercent(b)
			} else {
				b.WriteByte('%')
			}
		default:
			b.WriteRune(r)
		}
		slashes = 0
	}
	if quote {
		// The closing quote must not be escaped by the argument's own trailing backslashes.
		b.WriteString(strings.Repeat(`\`, slashes))
		b.WriteByte('"')
	}
}

// appendPercentSafe writes s with every % defused.
func appendPercentSafe(b *strings.Builder, s string) {
	for _, r := range s {
		if r == '%' {
			writePercent(b)
		} else {
			b.WriteRune(r)
		}
	}
}

// writePercent writes a % that cmd.exe's command line expansion keeps as one literal %. cmd.exe
// has no escape for % on its command line (%% stays %% there), so the % is followed by
// %cd:~,%: an empty substring of the always defined CD variable. The scan keeps the first %,
// whose would-be variable name is empty, resumes at the second, and expands the substring to
// nothing, so no %name% can form across it.
func writePercent(b *strings.Builder) { b.WriteString(`%%cd:~,%`) }

// Command is exec.Command, except that a batch file runs through the command interpreter with a
// command line built by its rules (BatchCommandLine), and an argument it cannot take makes the
// command fail to start with a BatchArgError; and it opens no console window (console.go). Every
// child goes through here or through Start. A relative name with a separator resolves against the current directory.
func Command(name string, arg ...string) *exec.Cmd {
	cmd := exec.Command(name, arg...)
	prepareBatch(cmd)
	quietConsole(cmd)
	return cmd
}

// CommandContext is Command with exec.CommandContext's cancellation.
func CommandContext(ctx context.Context, name string, arg ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, arg...)
	prepareBatch(cmd)
	quietConsole(cmd)
	return cmd
}
