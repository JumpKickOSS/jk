# Daemon

Every `jk` command talks to one resident daemon, `jkd`, per jk home (`$JK_HOME`, default `~/.jk`); the first command starts it. Do not kill it or hunt its processes with `ps`, and do not restart it to clear a build: `-F` redoes the work.

- `jk status` (`jk daemon status`): the daemon, its jobs, memory and endpoints, the MCP URL among them; `-O jsonl` has the fields.
- `jk daemon stop`: after its jobs finish; `--now` cancels them. `jk daemon restart`.
- Its log is `<home>/daemon/jkd.log`. `jk doctor` checks the install.
- MCP: `jk mcp` relays a stdio client to the daemon's `/mcp`; `jk agents` writes each coding agent's configuration for it.
- A private `JK_HOME` gives a sandbox its own daemon, cache and store.
