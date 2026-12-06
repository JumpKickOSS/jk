# $name$

Interactive Java CLI built on [JLine]. Scaffolded from the JumpKick `java/cli-native` template.

```bash
jk build          # JVM build — no GraalVM required
jk run            # start the interactive shell
jk test           # unit tests for the command evaluator
```

## Native image

Native builds are opt-in per project. Enable them in `jk.toml`:

```toml
[java.native]
enabled = "always"
```

then build the binary (JumpKick provisions/uses a GraalVM JDK):

```bash
jk native
```

JLine ships GraalVM reachability metadata, and the shell falls back to a dumb terminal
where a native terminal provider is unavailable, so the native build works without extra
configuration. With `enabled = "always"`, plain `jk build` (and `jk run`) also run the
native-image step — keep it off while iterating on the JVM if you prefer faster builds.
GraalVM must be available (`GRAALVM_HOME`, a project JDK with `native-image`, or the
client-resolved Graal install used by `jk native` / `jk install`).

The project has no `[java.image]` table: the native binary runs on its own, so it ships as itself
rather than inside a container image.

[JLine]: https://github.com/jline/jline3

## Tiers, null checking and guards

Every package is `@NullMarked` and `[java.nullness]` checks it with NullAway at compile time: a type is
non-null unless it says `@Nullable`.

`jk test` is the fast tier; `jk test -s integration` (or `network`, `slow`, `bench`) runs the
tests tagged with that cost, and `jk test -g` runs the fast tier and `integration` together. No framework pack fits a plain CLI, so `jk-guards.toml` is a small house
baseline: a `file-size` cap, and a `forbid` that proves it bites against
`guard-fixtures/no-soft-reference/` (`jk guard explain` lists both).
