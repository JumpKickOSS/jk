package output

// AgentEnv is the variable that forces agent mode on (truthy) or turns its auto-detection off
// (falsy).
const AgentEnv = "JK_AGENT"

// SpawnedVars are set on the commands a coding-agent CLI spawns; a non-blank value is the mark.
// Names that only identify a session are not here.
var SpawnedVars = []string{
	"GROK_AGENT", "CLAUDECODE", "AI_AGENT", "CURSOR_AGENT", "CODEX_THREAD_ID", "CODEX_SANDBOX", "GEMINI_CLI",
}

// Spawned reports whether a coding-agent CLI spawned this process, whatever its terminal.
func Spawned(env Env) bool {
	for _, k := range SpawnedVars {
		if env.nonBlank(k) {
			return true
		}
	}
	return false
}

// AgentRequested decides agent mode: explicit (-a/--agent) forces it; JK_AGENT forces it either
// way when it reads as a boolean; otherwise it turns on only when stdout is not a terminal, is not
// a JSON stream, and a coding-agent CLI marked the process.
func AgentRequested(explicit bool, env Env, stdoutTTY, machineStdout bool) bool {
	if explicit {
		return true
	}
	if v, ok := env.boolean(AgentEnv); ok {
		return v
	}
	if machineStdout || stdoutTTY {
		return false
	}
	return Spawned(env)
}
