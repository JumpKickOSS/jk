package args

import "strings"

// BaseName is the invocation name from argv[0]: directories stripped (either slash), lower-cased,
// ".exe" removed; "" when nothing is left.
func BaseName(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	name := path
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.ToLower(name)
	return strings.TrimSuffix(name, ".exe")
}

// JkxName is the program name that runs a tool: the binary invoked as it (a link beside jk, an
// installer's shim) is `jk tool run`.
const JkxName = "jkx"

// JkxPrefix is what invoking the binary as JkxName puts before the arguments.
var JkxPrefix = []string{"tool", "run"}

// RewriteForProgramName makes an invocation as "jkx" exactly "jk tool run ...", --help included,
// so the alias has one mental model. Any other program name returns args unchanged.
func RewriteForProgramName(args []string, programName string) []string {
	if programName != JkxName {
		return args
	}
	out := make([]string, 0, len(JkxPrefix)+len(args))
	return append(append(out, JkxPrefix...), args...)
}
