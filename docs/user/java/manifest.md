# jk.toml for JumpKick Java

One `jk.toml` per project. The top level holds only what every language has; the JVM's settings
live under `[java]`. The full format, with every split table, is [docs/manifest.md](../../manifest.md).
This page is the short version.

## The core (top level)

| Key | What |
|---|---|
| `name`, `version`, `description` | Identity. A member without `version` takes the root's |
| `pack = "java"` | Only when several harnesses could claim the member |
| `[workspace] members` | Member paths and globs (`exclude` too). `modules` is refused with a hint |
| `[uses]` | `<member> = "<output kind>"`: a typed edge between members |
| `[env]`, `[config]`, `[profiles.<name>]` | Environment policy, CLI preferences, profiles |
| `[test]`, `[publish]`, `[format]` | The neutral halves of those lanes (below) |
| `[guards]`, `[release]`, `[graph]`, `[run]`, `[dev]`, `[audit]` | Lanes kept whole for their subsystem |

Any other top-level name is an error naming the nearest valid spelling. A Java key written at the
top level is pointed at its place: `[dependencies]` gets "did you mean [java.dependencies]?".

## `[java]`

| Key or table | What |
|---|---|
| `[java] version = 25` | The language level (`--release`) and the toolchain request. `java = 25` at the top level is refused with what to write |
| `group`, `jdk`, `layout`, `sources`, `javadoc`, `kotlin`, `groovy`, `scala`, `node` | Keys under `[java]` |
| `[java.dependencies]`, `[java.test-dependencies]`, other `*-dependencies` | Declared dependencies ([dependencies.md](dependencies.md)) |
| `[java.managed-dependencies]`, `[java.repositories]` | Managed versions, repositories |
| `[java.javac]`, `[java.javac.plugins.<Name>]` | Compiler options and plugins (Error Prone, NullAway) |
| `[java.build]` | `extra-src` (more source roots), `include-src` and `exclude-src` (which main sources compile, below) |
| `[java.jar]` | `exclude`: globs over entry names the jar leaves out (the jar plugin's `<excludes>`, Gradle's `jar { exclude(…) }`) |
| `[java.application]` | `main` (what `jk run` starts), `jvm-args`, `assembly`, `lib-dir` |
| `[java.test]` | JVM half of testing: `jvm-args`, `system-properties`, `fixtures`, `jdk` (the tests' Java line, [tests.md](tests.md)), … |
| `[java.publish]` | POM metadata, `repository`, `hold` |
| `[java.format]` | Per-language style, import order |
| `[java.<plugin-id>]` | A build plugin's table: `[java.antlr]`, `[java.protobuf]`, `[java.spring-boot]`, … |
| `[workspace.java.dependencies]` | The workspace's version catalog |
| `[profiles.<name>.java]` | A profile's Java settings |

**Which sources compile.** Every `.java` file under a source root compiles, unless the build says
otherwise: `[java.build] include-src` narrows the main compile to the files its globs match and
`exclude-src` leaves files out after that; `[java.test] include-src` and `exclude-src` do the same
for the tests. A glob is over a file's path under the root it is in (`src/main/java`, an
`extra-src` root), `**/` also matching at the root, a trailing `/` a whole directory: what
maven-compiler-plugin's `<includes>`, `<excludes>`, `<testIncludes>` and `<testExcludes>` say, and
what `jk import` writes from them (guava-gwt: `exclude-src = ["**/ForceGuavaCompilation*"]`), and
from a Gradle source set's `java { include(…) exclude(…) }` (`main` and `test`). The
compile, the Kotlin and Groovy compiles that read the Java beside them, the javadoc and `jk guard`
take the same files; in the code graph a left-out file has syntactic facts only.

A root's `[java…]` tables are inherited by its members. An unknown key inside `[java]` is the Java
harness's error, not the core's.

## The split tables

`[test]`, `[publish]` and `[format]` are split: what any language has stays in the core table,
the JVM's half goes in `[java.test]`, `[java.publish]`, `[java.format]`. A key in the wrong half is
an error that names where it goes. Examples: `[test] suites`, `env`, `quarantine` are core;
`[java.test] jvm-args` is Java's. `[publish] sign`, `key-file`, `sbom`, `provenance` are core;
`[java.publish] repository`, `licenses`, `scm` are Java's.

## The lock

`jk-lock.toml` sits at the workspace root, one per workspace. Commit it
([dependencies.md](dependencies.md)).

## Moving from the old flat format

The old Java jk wrote Java keys at the top level. `packs/java/cmd/jk-manifest-rewrite` rewrites a
file or a whole workspace, keeping comments and layout:

```
go run ./packs/java/cmd/jk-manifest-rewrite --check <dir>   # what would change; exit 1 if anything
go run ./packs/java/cmd/jk-manifest-rewrite <dir>
```

jkd does not read the flat format.

## What is missing

- No `jk.toml` schema file for editors (the old jk shipped `jk.toml.schema.json`); not found here.
- The core does not read `[release]`, `[graph]`, `[run]` or `[dev]` yet; the Java harness reads
  `[guards]` and `[audit]`. The core reads one lane key itself, `[format] enforce`.
- No harness applies `[profiles.<name>]` yet: `-p` is checked against the root and sent, nothing
  more.
- `[java.application] lib-versions = false` is not applied.
- Error positions from the Java harness's model refer to its internal translated text, not your
  file (`docs/manifest.md`, "The Java pack's edge").
- The rewriter loses comments inside an inline table it splits, and refuses layouts it cannot
  express.
