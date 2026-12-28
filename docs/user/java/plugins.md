# Build plugins: declaring, trusting and writing one

JumpKick Java runs build plugins through one bridge (`PH/Plugins.java`): jk's own plugins
(protobuf, antlr, Spring Boot, Quarkus, …), which ship beside the Java pack, and **third-party
plugins** a project declares by a jar it pins, by path or by Maven coordinate
(`PH/ThirdPartyPlugins.java`). A third-party plugin's code never runs until you have trusted that
jar on your machine.

## Running a code generator jk has no table for

A `[java.generate.<name>]` table runs a generator's own command-line tool before the compile and
compiles what it writes with the module. JavaCC, for one, which `jk import` reports and leaves to you:

```toml
[java.generate.javacc]
tool = "net.java.dev.javacc:javacc:7.0.13"
main = "javacc"
inputs = ["src/main/javacc/com/acme/Calc.jj"]
args = ["-OUTPUT_DIRECTORY=${out}/com/acme", "${in}"]
```

- `tool` is the tool's coordinate, fetched with what it depends on and pinned by `jk lock`; `main` is
  the class to run, for a jar that names none.
- `inputs` lists the files or globs the tool reads: a change to one of them runs it again. In `args`,
  `${in}` is the first input, `${inputs}` all of them, `${out}` the folder the sources go to and
  `${module.dir}` the module's own.
- A generator that reads another's output (JJTree before JavaCC) needs one tool that runs both, or
  the generated sources kept in the tree.

Protobuf, ANTLR 4, OpenAPI, Avro, jOOQ, JAXB and JSON Schema have tables of their own.

## Changing the classes after the compile

A `[java.transform.<name>]` table runs a command-line tool over the classes the compiler wrote: a
bytecode weaver or enhancer, or a class of the module itself, as HikariCP writes the bodies of its
proxies and Joda-Time its time zones:

```toml
[java.transform.proxies]
main = "com.zaxxer.hikari.util.JavassistProxyFactory"
classpath = "compile"
args = ["${module.dir}"]

[java.transform.aspects]
tool = "org.aspectj:aspectjtools:1.9.24"
main = "org.aspectj.tools.ajc.Main"
classpath = "compile"
args = ["-inpath", "${classes}", "-d", "${classes}", "-classpath", "${classpath}"]
```

What the step leaves is the member's classes for everything that follows: the tests, the jar, the
image, `jk run`, and the members that depend on it, which may compile against a class the step
added. It is cached: it runs again when the classes, its inputs, its class path or its table change.

- `main` is the class to run. `tool` is the coordinate of a tool, pinned by `jk lock`; without it the
  class is the module's own or one of its dependencies'.
- `classes = "test"` changes the test classes, before the tests run. The default is `main`.
- `classpath` puts the module's class path on the run: `compile` or `runtime` for the main classes,
  `test` for the test classes. Without a `tool` it is `runtime` (or `test`), with one it is empty.
- **The tool runs in a folder of its own**, laid out like the module: the classes are at
  `target/classes` (`target/test-classes`), and of the module's other files only those that `inputs`
  lists (files or globs) are there, at the same paths. What it writes anywhere but among the classes is
  dropped. Resources are not in the folder unless `inputs` lists them.
- In `args` and `jvm-args`, `${classes}` is the folder of the classes to change, `${module.dir}` the
  folder the tool runs in, `${classpath}` the class path, `${in}` the first input and `${inputs}` all
  of them. `env` and `secret-env` set variables.
- Several tables run in the order they are written, each on what the one before it left.
- `jk guard`, the code graph and `target/classes` keep the classes as the compiler wrote them.

`jk import` writes the table for `exec-maven-plugin` executions of Java in the phases `compile`,
`process-classes`, `test-compile` and `process-test-classes`, when it understands all they say. Other Maven
steps (antrun, weavers' plugins) and Gradle's tasks are reported and left to you. `jk export maven` writes
a step without a `tool` for that plugin; the others, and all of them for Gradle, are named as dropped.

## Declaring a plugin

```toml
[java.plugins]
hello = { path = "../hello-plugin/target/hello-plugin-0.1.0-SNAPSHOT.jar", sha256 = "8799b029…5c65f186" }
# or, published to a repository the member reads:
# hello = { coordinate = "com.example:hello-plugin:0.1.0", sha256 = "8799b029…5c65f186" }

[java.hello]
greeting = "Hello from a jk plugin"
```

- `sha256` is the jar's sha256 (`sha256sum <jar>`), required for either pin.
- `path` is the jar, relative to the member (or absolute). A plugin built by any build but a
  release is named for the next release's snapshot
  ([packaging.md](packaging.md#output-names-a-snapshot-unless-it-is-a-release)), and its jar names
  the worker host (`cc.jumpkick.plugin.process.PluginMain`).
- `coordinate` (or `group`, `name` and `version`) names a jar a repository serves: the member's
  `[java.repositories]`, the workspace root's and the ones every project reads. Its POM's runtime dependencies are the
  jars the plugin runs on.
- The table the plugin owns (`[java.hello]`: `table = "hello"` in the plugin's `jk-plugin.toml` names
  it under `[java]`) is checked against the plugin's schema, as for jk's own plugins. A message about
  it, jk's or the plugin's, names it as you wrote it: `[java.hello].greeting is required`.
- jk copies the jar into its store (a coordinate pin: fetches it, at those bytes only) and hashes
  the copy. If it does not match the pin, the build stops naming both, or naming the pin when a
  repository serves other bytes under that version. The copy is what runs, so a jar replaced after
  the check never runs.

## The lock

`jk lock` (and a build whose manifest changed) writes one `[[pack.java.plugin]]` row per declared plugin:

```toml
[[pack.java.plugin]]
name = "com.example:hello-plugin"
version = "0.1.0"
checksum = "sha256:8799b029…"
closure = [
  "com.example:hello-extra:1.0 sha256:4c1e…",
  "cc.jumpkick:jk-plugin-sdk:0.75.0 sha256:3747…",
  "cc.jumpkick:jk-host:0.75.0 sha256:31f3…",
]
members = ["greeter"]
source = "acme+https://repo.example.com/maven/"
```

- `closure` is every other jar the plugin runs on, each by the digest of the bytes fetched when it
  was locked: a coordinate pin's POM runtime closure, and the SDK the plugin compiled against
  (`cc.jumpkick:jk-plugin-sdk` and `cc.jumpkick:jk-host` at its manifest's `[plugin] sdk`) when that
  closure lacks it; for a path pin, that SDK alone. None of them joins the member's own classpaths.
- A build fetches and loads each jar at those bytes only, from jk's store or the repository, and
  checks a store copy again once it changed on disk. A repository that serves other bytes under a
  pinned version stops the build, naming the jar, the pin and the plugin; nothing of the plugin runs:
  `plugin hello: jk-lock.toml pins com.example:hello-extra:1.0 of its closure at sha256 4c1e…, but the
  repositories serve other bytes under that version; … run jk update com.example:hello-plugin`.
- A lock that does not cover a declaration (no row, a row for other bytes than `sha256`, no closure)
  stops a frozen build: `jk-lock.toml does not cover greeter's jk.toml: …; run jk lock`.
- `jk lock` keeps a row that still pins the declared jar, closure and all; `jk update` (every plugin)
  or `jk update com.example:hello-plugin` (that one) resolves the closure again and pins what the
  repositories serve now. Over a member's rows that a merge or an edit changed, `jk lock` resolves the
  closure again too, at the versions it names.

## Trusting it

The first build of a project with an untrusted plugin stops before anything of the member is
planned or anything of the plugin is loaded:

```
error: greeter: not built: plugin hello (path:hello:local, the jar at ../hello-plugin/target/hello-plugin-0.1.0-SNAPSHOT.jar,
sha256 8799b0…) is not trusted to run build code on this machine; nothing of it ran.
Trust it first: jk trust plugin sha256:8799b0…
```

| Command | What |
|---|---|
| `jk trust plugin sha256:<hex>` | Trust the jar with these bytes |
| `jk trust list` | Trusted URL prefixes, then `plugin …` entries |
| `jk trust remove sha256:<hex>` | Revoke. The next build refuses again, even when every action is cached |

- Trust is kept per user in `<jk home>/state/trusted-plugins.toml`, one row per jar.
- A jar pinned by path is trusted by its bytes. A rebuilt jar has another digest and is untrusted
  until you trust it again. `jk trust plugin path:hello` is refused, because a name would survive a
  swap of the jar behind it.
- A revoke, or a jar rewritten in place, refuses the very next build, even one started at once
  whose every action is cached: the trust list and the jar are read by content once their stamps
  moved, and the worker checks both again before it forks.
- Nothing is trusted because it is in your workspace or because of its group. No
  declared plugin is trusted implicitly.
- A plugin pinned by coordinate is trusted the same way, by its jar's bytes (the `sha256` it
  declares). Hand edits to the file are allowed.

## What a trusted plugin runs as

- Its own JVM (`-Xmx512m`, leased by jkd), started by a pack worker, classpath = the jar and its
  locked closure from jk's store. The same mechanism as jk's own plugins. Cancelling the build kills the
  JVM and everything it started. Always a JVM of its own, whatever its id: only jk's own lint and
  Quarkus plugins run inside the pack's host, and only from the pack's own plugin folder.
- Environment: only `PATH`, `HOME`, `USER`/`USERNAME`/`LOGNAME`, locale, `TZ`, the temp directory
  variables, `JAVA_HOME` and Windows' system variables. No `JK_*` variable and no token from your
  shell.
- No repository login. A step that declares the `repositories` input (`In.repositories()`) gets
  each routed repository's id, URL, proxy and claimed groups, and the groups of the repositories
  the project blocks, never its login: jk's own plugins (Quarkus) are
  handed logins as they run, a trusted third-party plugin is not. When a repository its step is
  routed to has a login, the step stops before it runs: `plugin hello's step gen needs the login
  for corp; third-party plugins are not given logins`. Trust is for running the jar's code; a grant
  of one repository's login to a trusted plugin does not exist yet.
- Its steps are cached actions. The key includes the plugin's code (the jar's and its closure's
  digests), its config and its declared inputs. A second build replays them without forking.
- It is **not sandboxed**: like any build code, it can read and write what you can, and use the
  network. The trust prompt is the boundary.

## Writing a plugin

A plugin is an ordinary library depending on the SDK, with two layers:

- `src/main/resources/jk-plugin.toml`, the declarative layer jk reads without running anything:
  `[plugin]` (`id`, `table`, `version`, `sdk`, `jk-compat`), `[schema]`, `[code] protocol-prefix`,
  and contributions such as `[[contribute.compiler-args]]`. `table` is one bare name, the table's
  under `[java]`: with `table = "hello"` users write `[java.hello]`.
- The code layer: a class implementing `cc.jumpkick.plugin.Plugin` and
  `cc.jumpkick.plugin.build.BuildPlugin`, listed in
  `META-INF/services/cc.jumpkick.plugin.Plugin`. `register` declares steps
  (`TaskSpec.named(…).inputs(…).outputs(…).contributesResources(…)` or `.contributesSources(…)`).
  A step reads its table through `PluginConfig`, by the schema's keys; the config's own messages name
  the key as the user wrote it (`[java.hello].greeting`). Write a message of your own the same way:
  jk shows it unchanged.

The SDK is `cc.jumpkick:jk-plugin-sdk` with `cc.jumpkick:jk-host`, published with each jk release
from `packs/java/jvm/shared/plugin-sdk`. `jk new -t plugin` starts a plugin on the SDK of the jk that
runs it; `e2e/testdata/javaplugin` has a small one.

## What is missing

- A declared plugin may generate sources and resources and run checks. A packager, a step that
  replaces the compiled classes (use a `[java.transform]` table) or feeds the test JVMs, lock
  closures and plugin commands are refused, or warned for commands.
- A declared plugin may not take the id, table or alias of one of jk's own plugins (`quarkus`,
  `lint`, `generate`, … in any case). The member is refused as its manifest is read, before its lock
  is resolved and before anything runs: rename the alias, and the plugin's `[plugin] id` and
  `table`.
- No sandbox: no file-system or network confinement of plugin code.
