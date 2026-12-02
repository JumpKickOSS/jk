# Build plugins: declaring, trusting and writing one

JumpKick Java runs build plugins through one bridge (`PH/Plugins.java`): jk's own plugins
(protobuf, antlr, Spring Boot, Quarkus, …), which ship beside the Java pack, and **third-party
plugins** a project declares by a jar it pins (`PH/ThirdPartyPlugins.java`). A third-party plugin's
code never runs until you have trusted that jar on your machine.

## Declaring a plugin

```toml
[java.plugins]
hello = { path = "../hello-plugin/target/hello-plugin-0.1.0-SNAPSHOT.jar", sha256 = "8799b029…5c65f186" }

[java.hello]
greeting = "Hello from a jk plugin"
```

- `path` is the jar, relative to the member (or absolute). `sha256` is the jar's sha256: `sha256sum
  <jar>`. Both are required. A plugin built by any build but a release is named for the next
  release's snapshot ([packaging.md](packaging.md#output-names-a-snapshot-unless-it-is-a-release)),
  and its jar names the worker host (`cc.jumpkick.plugin.process.PluginMain`) as the Java-only jk's
  does, so the same sources make the same bytes under either jk and one pin serves both.
- The table the plugin owns (`[java.hello]`, as the plugin's `jk-plugin.toml` names it) is checked
  against the plugin's schema, as for jk's own plugins.
- jk copies the jar into its store and hashes the copy. If it does not match the pin, the build
  stops with both digests. The copy is what runs, so a jar replaced after the check never runs.
- The lock gets a `[[plugin]]` row (`path:hello`, `local`, the digest) and the SDK the plugin was
  compiled against: `cc.jumpkick:jk-plugin-sdk` and `cc.jumpkick:jk-host` at the version in its
  manifest's `[plugin] sdk`, as `plugin`-scoped rows, resolved from the member's repositories.
- A manifest written for the Java-only jk (`[plugins]`, `[hello]` at the top level) is moved under
  `[java]` by `jk migrate`.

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

- Trust is kept per user in `<jk home>/state/trusted-plugins.toml`, in the format the Java-only jk
  used, so either jk reads the other's list.
- A jar pinned by path is trusted by its bytes. A rebuilt jar has another digest and is untrusted
  until you trust it again. `jk trust plugin path:hello` is refused, because a name would survive a
  swap of the jar behind it.
- A revoke, or a jar rewritten in place, refuses the very next build, even one started at once
  whose every action is cached: the trust list and the jar are read by content once their stamps
  moved, and the worker checks both again before it forks.
- Nothing is trusted because it is in your workspace or because of its group. The Java-only jk
  trusted `cc.jumpkick` plugins implicitly. This jk trusts no declared plugin implicitly.
- Hand edits to the file are allowed. A `group:` entry (`com.example:`) is accepted for later
  coordinate pins and covers no path pin.

## What a trusted plugin runs as

- Its own JVM (`-Xmx512m`, leased by jkd), started by a pack worker, classpath = the jar and its
  SDK floor from jk's store. The same mechanism as jk's own plugins. Cancelling the build kills the
  JVM and everything it started. Always a JVM of its own, whatever its id: only jk's own lint and
  Quarkus plugins run inside the pack's host, and only from the pack's own plugin folder.
- Environment: only `PATH`, `HOME`, `USER`/`USERNAME`/`LOGNAME`, locale, `TZ`, the temp directory
  variables, `JAVA_HOME` and Windows' system variables. No `JK_*` variable and no token from your
  shell.
- No repository login. A step that declares the `repositories` input (`In.repositories()`) gets
  each routed repository's id, URL and proxy, never its login: jk's own plugins (Quarkus) are
  handed logins as they run, a trusted third-party plugin is not. When a repository its step is
  routed to has a login, the step stops before it runs: `plugin hello's step gen needs the login
  for corp; third-party plugins are not given logins`. Trust is for running the jar's code; a grant
  of one repository's login to a trusted plugin does not exist yet.
- Its steps are cached actions. The key includes the plugin's code (the jar's and the floor's
  digests), its config and its declared inputs. A second build replays them without forking.
- It is **not sandboxed**: like any build code, it can read and write what you can, and use the
  network. The trust prompt is the boundary.

## Writing a plugin

A plugin is an ordinary library depending on the SDK, with two layers:

- `src/main/resources/jk-plugin.toml`, the declarative layer jk reads without running anything:
  `[plugin]` (`id`, `table`, `version`, `sdk`, `jk-compat`), `[schema]`, `[code] protocol-prefix`,
  and contributions such as `[[contribute.compiler-args]]`.
- The code layer: a class implementing `cc.jumpkick.plugin.Plugin` and
  `cc.jumpkick.plugin.build.BuildPlugin`, listed in
  `META-INF/services/cc.jumpkick.plugin.Plugin`. `register` declares steps
  (`TaskSpec.named(…).inputs(…).outputs(…).contributesResources(…)` or `.contributesSources(…)`).

The SDK is `cc.jumpkick:jk-plugin-sdk` with `cc.jumpkick:jk-host`. The newest published release is
0.60.0, from the Java-only jk. The Go-era SDK is built from `packs/java/jvm/shared/plugin-sdk` and
is not published yet. A plugin compiled against 0.60.0 runs unchanged on its 0.60.0 floor
(jk-examples' `05-recipes/plugins/jk-plugin`). See `e2e/testdata/javaplugin` for a small one.

## What is missing

- Coordinate pins (`group`/`name`/`version` or `coordinate = "g:a:v"`) are refused by name. Only
  path pins run.
- A declared plugin may generate sources and resources and run checks. A packager, a step that
  replaces the compiled classes or feeds the test JVMs, lock closures and plugin commands are
  refused, or warned for commands.
- A declared plugin may not take the id, table or alias of one of jk's own plugins (`quarkus`,
  `lint`, `generate`, … in any case). The member is refused as its manifest is read, before its lock
  is resolved and before anything runs: rename the alias, and the plugin's `[plugin] id` and
  `table`.
- No sandbox: no file-system or network confinement of plugin code, in this jk or in the old one.
