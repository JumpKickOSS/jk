# $name$

A JumpKick build plugin. It owns the `[java.$name$]` table of a consumer's `jk.toml` and registers
one command, `$name$`, that prints the table's `greeting`. JumpKick does not run a plugin's
commands yet; the unit test calls it.

```text
jk.toml                                   # compiles against cc.jumpkick:jk-plugin-sdk
src/main/resources/jk-plugin.toml         # [plugin] id, table, sdk, jk-compat; [schema]; [code]
src/main/resources/META-INF/services/cc.jumpkick.plugin.Plugin
src/main/java/.../$name;format="Camel"$Plugin.java   # the code layer JumpKick forks as a worker
```

```bash
jk test          # unit tier
jk build         # target/$name$-0.1.0-SNAPSHOT.jar is the plugin
```

`jk-plugin.toml` is data JumpKick reads itself: the schema validates a consumer's `[java.$name$]` table, and
`[[contribute.*]]` tables shape a build with no code running. The class registers steps,
packagers and commands; its protocol prefix must equal `[code] protocol-prefix`.

A consumer pins the jar by content and trusts its code layer before JumpKick forks it:

```toml
[java.plugins]
$name$ = { path = "vendor/$name$-0.1.0-SNAPSHOT.jar", sha256 = "<sha256sum of the jar>" }

[java.$name$]
greeting = "hi"
```

```bash
jk trust plugin sha256:<sha256sum of the jar>
```

`sdk` in `jk-plugin.toml` and the `jk-plugin-sdk` pin in `jk.toml` name the same release: a
consumer's lock pins the worker's SDK at it. `jk-compat` is the oldest JumpKick that loads the plugin.

Before 1.0 a release may move an SDK type, so the plugin is rebuilt against the release it runs on,
with both versions moved to it.

Every package is `@NullMarked` and `[java.nullness]` checks it with NullAway at compile time: a type is
non-null unless it says `@Nullable`.
