package jvmtool

import (
	"strings"

	"jumpkick.build/jk/packsdk"
	"jumpkick.build/jk/protocol"
)

// JDKKind is the toolchain kind a JVM build tool runs on: the JDK kind the Java pack declares and
// jkd's store holds.
const JDKKind = "jdk"

// NeverInput are what no JVM build tool reads as a source: version control, IDE state, jk's own
// files and directories. Each pack adds its tool's own state and output.
var NeverInput = []string{
	".git/**", ".hg/**", ".svn/**", ".idea/**", ".vscode/**", ".jk/**", "**/node_modules/**",
	".claude/**", "**/.DS_Store", "jk-results.md", "AGENTS.md", "CLAUDE.md", ".mcp.json",
}

// An Action is a build's one invocation of its tool for a verb, or why there is none, and the test
// selection it applied. jdk is the token of the JDK bound to the member, "" for none.
type Action[M any] func(m M, jdk string, plat protocol.Platform, verb string, req *protocol.BuildRequest, env map[string]string) (*protocol.Action, []protocol.Diagnostic, []string)

// Plan answers plan/actions for pack, whose every build is one member with one action. plat is the
// platform pack/describe named, for a request that names none.
func Plan[M any](in protocol.PlanParams, plat protocol.Platform, pack string, members *packsdk.Members[*M], action Action[*M]) protocol.PlanResult {
	var out protocol.PlanResult
	jdks := map[string]string{}
	for _, b := range in.Toolchains {
		if strings.HasPrefix(b.Toolchain, "toolchain:"+JDKKind+":") {
			jdks[b.Member] = b.Toolchain
		}
	}
	if in.Platform.OS != "" {
		plat = in.Platform
	}
	for _, pi := range in.Members {
		m := members.Get(in.Root, pi.Member)
		if m == nil {
			out.Diagnostics = append(out.Diagnostics, packsdk.ErrDiag(pack+":plan", "", "member %s was not read", pi.Member))
			continue
		}
		a, diags, applied := action(m, jdks[pi.Member], plat, in.Verb, in.Request, in.Env)
		out.Diagnostics = append(out.Diagnostics, diags...)
		if a != nil {
			out.Actions = append(out.Actions, *a)
			if a.Tests != nil {
				out.AppliedTests = applied
			}
		}
	}
	return out
}
