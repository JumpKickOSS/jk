# Workspaces

The root `jk.toml` lists the members (`[workspace] members`). One `jk-lock.toml` lives at that root; members do not get their own lock.

From a member directory, `jk build` and `jk test` mean that member and what it depends on. `members` on `build` or `-m api,worker` selects members. Independent members build together (`-j`; the default is every core).

Each member's outputs stay in its own build directory. A member's language settings live under its language's table in its `jk.toml`, never at the top level.

`deps` edits the member whose `dir` you pass.
