# Packaging (JumpKick Java)

| | Shell | MCP |
|---|---|---|
| install into the local package repository | `jk install` | `build(kind=install)` |
| publish, a dry run unless upload | `jk publish --dry-run` | `publish()`* |
| a runnable bundle / a container image | `jk assemble` / `jk image` | |
| tag the version and move to the next | `jk release` | |

\* off the default tool list: `call(tool="publish", args={…})` runs it (`skill(tool="publish")` is its card).
