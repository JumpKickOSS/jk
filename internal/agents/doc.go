// Package agents wires coding agents to a project: jk's section of AGENTS.md, each agent's MCP
// server registration, the pre-tool hooks of Claude Code, Codex and Copilot CLI, the always-on
// rule files the other hosts read, and the hook's decisions. It is the earlier system's AgentSetup,
// AgentsGuide and AgentHook, in their file formats, with no language in the texts: what a
// language adds (its manifest table, the build tools the hook turns back, its skill pages) comes
// from its pack's agents directory ([LoadPack]).
//
// What is wired per agent:
//
//	Claude Code  CLAUDE.md imports AGENTS.md; .mcp.json mcpServers.jk; .claude/settings.json
//	             allows mcp__jk and jk's read/build verbs, asks for the outward ones, enables the jk server, PreToolUse hook on Bash
//	Cursor       .cursor/mcp.json mcpServers.jk; .cursor/rules/jk.mdc (always on)
//	VS Code      .vscode/mcp.json servers.jk (stdio), where the project has .vscode/
//	Gemini       .gemini/settings.json mcpServers.jk (trusted), context.fileName reads AGENTS.md
//	opencode     opencode.json(c) mcp.jk (local)
//	agy          .agents/rules/jk.md (always on)
//	Codex        .codex/config.toml [mcp_servers.jk]; .codex/hooks.json PreToolUse hook on Bash (Codex
//	             reads .codex/ in a trusted project, and runs a new hook once reviewed in /hooks)
//	Copilot CLI  .github/hooks/jk.json preToolUse hook on bash|powershell (--host copilot: its
//	             input and flat reply); reads AGENTS.md itself; MCP only machine-wide
//	Windsurf     .windsurf/rules/jk.md (always on); MCP only machine-wide
//	Zed          .zed/settings.json context_servers.jk (Zed reads AGENTS.md when the project has no
//	             .rules, so jk writes none)
//	Cline        .clinerules/jk.md; MCP only machine-wide
//	Kilo Code    .kilocode/mcp.json mcpServers.jk; .kilocode/rules/jk.md
//	Continue     .continue/mcpServers/jk.json mcpServers.jk; .continue/rules/jk.md (always applied)
//	Kiro         .kiro/settings/mcp.json mcpServers.jk; .kiro/steering/jk.md (always included). Kiro's
//	             hooks ask the agent rather than run a command, so it gets no hook
//
// Machine-wide (jk agents --global, [InstallGlobal]) registers the server in the user files under
// the home: ~/.cursor/mcp.json, ~/.gemini/settings.json, ~/.config/opencode/opencode.json,
// ~/.codex/config.toml, ~/.copilot/mcp-config.json (type local), ~/.codeium/mcp_config.json, Zed's
// settings.json, Cline's and Kilo Code's settings in each editor's global storage that exists,
// ~/.kiro/settings/mcp.json. The entry names no project (jk mcp serves the one its working
// directory is in; outside one its tools take a dir) and no hook is installed machine-wide.
//
// Every directory a setup creates is recorded ([Result.Dirs], then [Record] in the jk home), so a
// removal takes it out again when it is empty: install then remove leaves the tree as it was.
// jk doctor runs each installed hook with a sample call ([NewProbe]). The begin marker names the
// form the wiring was written in ([Begin], [GuideForm]): a newer jk regenerates an older wiring
// (cmd/jk form.go), and the home's user-level wiring by the form in [Record]
// (docs/design/project-form.md). It also lists the files the wiring holds ([WiringFile],
// files.go), so a later jk takes out what it no longer writes.
//
// Codex's config.toml is merged by its lines (only jk's table goes in or out; comments and order
// stay). Every JSON file is merged: jk's keys only, the rest kept in order, rewritten only when that
// changed it; a file jk cannot read as strict JSON is left alone with a note. A second run that
// has nothing new to say changes no file.
package agents
