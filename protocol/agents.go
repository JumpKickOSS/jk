package protocol

// AgentsSetupParams: agents/setup (client → jkd). jkd writes jk's section of the project's
// AGENTS.md and each coding agent's registration of jk's MCP server, hook and rules (or, with
// Remove, takes jk's entries back out), from the neutral texts and the project's packs' parts.
type AgentsSetupParams struct {
	// Dir is where the client stands; the setup is at its workspace root (else Dir).
	Dir string `json:"dir"`
	// Mode is detect (the agents Present, and those the project has files for; the default),
	// all, or none (AGENTS.md only).
	Mode string `json:"mode,omitempty"`
	// Present is the agents the client found on its machine (on its PATH, its environment, its
	// home): claude, cursor, gemini, opencode, agy, codex, copilot, windsurf, zed, cline, kilo,
	// continue, kiro.
	Present []string `json:"present,omitempty"`
	Remove  bool     `json:"remove,omitempty"`
	// Global wires (or unwires) the user-level files under Home instead of a project.
	Global bool   `json:"global,omitempty"`
	Home   string `json:"home,omitempty"`
}

// AgentsSetupResult is what a setup did.
type AgentsSetupResult struct {
	Root    string             `json:"root"`
	Changes []AgentsFileChange `json:"changes,omitempty"`
	// Wired is the agents wired (removing: unwired).
	Wired []string `json:"wired,omitempty"`
	Notes []string `json:"notes,omitempty"`
	// Warnings is what a removal could not do and the person must act on, each with its remedy:
	// the removal is not whole (jk agents -R fails).
	Warnings []string `json:"warnings,omitempty"`
}

// AgentsFileChange is one file a setup touched, relative to the root: created, inserted, updated,
// removed or deleted.
type AgentsFileChange struct {
	File   string `json:"file"`
	Change string `json:"change"`
}

// AgentsSkillParams: agents/skill (client → jkd). The skill's core page, one topic, or the topics.
type AgentsSkillParams struct {
	Dir   string `json:"dir,omitempty"`
	Topic string `json:"topic,omitempty"`
}

// AgentsSkillResult is the page (empty for a topic jk has not) and every topic.
type AgentsSkillResult struct {
	Text   string   `json:"text,omitempty"`
	Topics []string `json:"topics"`
}

// AgentsVerdictParams: agents/verdict (client → jkd). The verdict of a settled job as an agent
// in a shell reads it: the text the MCP build tool answers for the job, with the calls it names
// as jk's command line.
type AgentsVerdictParams struct {
	Job int64 `json:"job"`
}

// AgentsVerdictResult is the verdict; empty when the job has no settled record.
type AgentsVerdictResult struct {
	Text string `json:"text,omitempty"`
}
