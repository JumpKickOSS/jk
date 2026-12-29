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
| `group`, `jdk`, `layout`, `sources`, `javadoc`, `kotlin`, `groovy`, `scala`, `node` | Keys under `[java]`. A `kotlin` older than 2.4.10, a `groovy` older than 5.0 or a `scala` older than 3.1.2 is refused with the version to write, and so is one older than the dependencies need (its library is locked at the compiler's version) or cut short (`"5"` is no release; `"^5"` is the newest 5.x); a Groovy that only the dependencies bring may be older, and a warning then names the compiler that runs |
| `[java.dependencies]`, `[java.test-dependencies]`, other `*-dependencies` | Declared dependencies ([dependencies.md](dependencies.md)). `[java.test-processor-dependencies]` run on the tests alone, beside the main processors; `inherit = false` there leaves the main ones out of the tests. Processors run in the order they are declared, a workspace member's among them. Without `[java.processor-dependencies]` the main sources run every processor on their class path; one entry there ends that search ([more](#annotation-processors)) |
| `[java.managed-dependencies]`, `[java.repositories]` | The version, the `exclude` list, or both, of a library wherever it comes from ([more](dependencies.md#managed-dependencies)); repositories |
| `[java.javac]`, `[java.javac.plugins.<Name>]` | Compiler options and plugins (Error Prone, NullAway) |
| `[java.kotlinc]` | `args`: arguments of the Kotlin compiler ([below](#kotlin-compiler-arguments)) |
| `[java.nullness]` | Null checks at compile time (JSpecify, Error Prone, NullAway). Sources a build step wrote are not checked, so a generator needs no `exclude` |
| `[java.build]` | `extra-src` (more source roots), `include-src` and `exclude-src` (which main sources compile, below) |
| `[java.build-info]` | Writes `git.properties` (branch, commit, version, nearest tag) into the jar, and in a Spring Boot member `META-INF/build-info.properties`. `file` names the first otherwise. The times are the commit's, so one commit's builds are the same; a member outside a checkout gets no time |
| `[java.jar]` | `exclude`: globs over entry names the jar leaves out (the jar plugin's `<excludes>`, Gradle's `jar { exclude(…) }`) |
| `[java.application]` | `main` (what `jk run` starts; a build fails where neither the member nor its runtime class path has the class, and `jk code rename` edits it with the class), `jvm-args`, `assembly`, `lib-dir` (with it `lib-versions = false`, file names without versions, and `lib-exclude`) |
| `[java.test]` | JVM half of testing: `jvm-args`, `system-properties`, `fixtures`, `jdk` (the tests' Java line, [tests.md](tests.md)), … |
| `[java.publish]` | POM metadata, `repository`, `hold` |
| `[java.format]` | Per-language style, import order |
| `[java.<plugin-id>]` | A build plugin's table: `[java.antlr]`, `[java.protobuf]`, `[java.spring-boot]`, … A password there names a variable, `"env:DB_PASSWORD"`; one written out is refused. `[java.protobuf] test-exclude` leaves files out of the test protos |
| `[workspace.java.dependencies]` | The workspace's version catalog |
| `[profiles.<name>.java]` | A profile's Java settings |

**Which sources compile.** Java is compiled from `src/main/java`, and from `src/main/groovy` and
`src/main/scala` beside those languages, as with Gradle and Maven; the tests' from the same folders of
`src/test`. Not from `src/main/kotlin`: name it in `[java.build] extra-src` if its Java is to be
compiled. A source in a member's folders that nothing compiles gets a warning (`java:not-compiled`).
A folder that `extra-src` names inside the member is compiled as `src/main` or `src/test` is, its Kotlin,
Groovy and Scala too (in `kotlin`, `groovy` and `scala` folders of its own, or directly in it), and is never a
test suite, wherever it lies. One outside the member (`../shared/src`) takes Java alone. The folders of
`[java.resources]` and the `webapp` of `[java.war]` lie inside the member.

**A member inside another member.** With members `shop` and `shop/core`, what lies in `shop/core` is
`core`'s alone: it is no test suite of `shop`, and no source or resource of it, whichever `jk.toml` lists the
two. The same holds for a folder with a `jk.toml` of its own beside `shop`'s sources, on no list. To share a
folder of `core` with `shop`, name it in `extra-src`.
Every `.java` file under a source root compiles, unless the build says otherwise: `[java.build] include-src` narrows the main compile to the files its globs match and
`exclude-src` leaves files out after that; `[java.test] include-src` and `exclude-src` do the same
for the tests. A glob is over a file's path under the root it is in (`src/main/java`, an
`extra-src` root), `**/` also matching at the root, a trailing `/` a whole directory: what
maven-compiler-plugin's `<includes>`, `<excludes>`, `<testIncludes>` and `<testExcludes>` say, and
what `jk import` writes from them (guava-gwt: `exclude-src = ["**/ForceGuavaCompilation*"]`), and
from a Gradle source set's `java { include(…) exclude(…) }` (`main` and `test`). The
compile, the Kotlin and Groovy compiles that read the Java beside them, the javadoc and `jk guard`
take the same files; in the code graph a left-out file has syntactic facts only. Globs that leave
out every source there is get a warning (`java:no-sources`): the build passes with nothing compiled.

<a id="annotation-processors"></a>
**Which annotation processors run.** Those of `[java.processor-dependencies]`, and none else, where the table has an
entry. Without one the main sources run every processor that registers itself on their class path, brought by another
library too, as javac before JDK 23 did; `args = ["-proc:none"]` in `[java.javac]` runs none, and
`"-processor", "com.example.Own"` those classes alone. The tests run what the main sources do, and what
`[java.test-processor-dependencies]` adds; `inherit = false` there leaves the main ones out. In Kotlin, KSP processors run
over the Kotlin and the Java, other processors over the Java alone: jk has no kapt.
`jk import` keeps what the build ran. A POM that names no `<annotationProcessorPaths>` gets no table, or `-proc:none`
where it is built on JDK 23 or later, whose javac does not search. Gradle runs what `annotationProcessor` and
`testAnnotationProcessor` hold and nothing on a class path, so an import writes both tables, `inherit = false` where the
tests lack one of main's, and `-proc:none` where a class path holds a processor that Gradle left alone.

**What annotation processors read beside the sources.** Lombok's `lombok.config` counts as a source of each
compile that runs Lombok: every one beside or above a source, up to the first with
`config.stopBubbling = true`, and what its `import` lines name, in the workspace or outside it. So does
a file or directory that an option of a processor or a compiler plugin names by its absolute path
(`-Astubs=/path/to/stubs`). One that is edited, added, renamed or removed compiles the member in full.

A root's `[java…]` tables are inherited by its members. An unknown key inside `[java]` is the Java
harness's error, not the core's.

## The split tables

`[test]`, `[publish]`, `[format]` and `[image]` are split: what any language has stays in the core
table, the JVM's half goes in `[java.test]`, `[java.publish]`, `[java.format]`, `[java.image]`. A key in the wrong half is
an error that names where it goes. Examples: `[test] suites`, `env`, `quarantine` are core;
`[java.test] jvm-args` is Java's. `[publish] sign`, `key-file`, `sbom`, `provenance` are core;
`[java.publish] repository`, `licenses`, `scm` are Java's. `[image] base`, `registry`, `platforms` are
core; `[java.image] main`, `aot-cache` (a startup cache in the image; off Linux it needs a container
engine) are Java's.

## The lock

`jk-lock.toml` sits at the workspace root, one per workspace. Commit it
([dependencies.md](dependencies.md)).

## What a member takes from the workspace root

A member takes from the root what it does not write itself: `version`, `[java]
group` and `version` (the Java level), the `kotlin`, `groovy` and `scala` versions, the catalog
(`[workspace.java.dependencies]`), the BOMs and managed pins, and these workspace facts:

| Root table | What a member gets |
|---|---|
| `[profiles.<name>]` (with `[profiles.<name>.java]`) | every profile the root declares; one the member declares too is merged (`env` and `jvm-args` add, a name both set takes the root's value; the root's `javac` and `kotlinc` win) |
| `[test.suites.<name>]` | every suite the root declares; a member may add `env`, `jvm-args`, `system-properties` or a `timeout` to one, not change which tests it claims |
| `[publish]` with `[java.publish]` | the root's whole table when the member writes none, except `skip` |
| `[image]` with `[java.image]` | the facts of all its images (registry, tag, base, user, env, labels, platforms, engine, `aot-cache`, `referrers`, `sigstore`), never the image's name, entry point or ports |
| `[env] scope` | the root's when the member names none (`require`, `optional` and `vars` stay the root's) |

## What is missing

- No `jk.toml` schema file for editors (the old jk shipped `jk.toml.schema.json`); not found here.
- The core does not read `[release]` or `[run]` yet (`[dev]` is `jk dev`'s), and of `[graph]` only `aliases`
  (`jk code query`); the Java harness reads
  `[guards]` and `[audit]`. The core reads one lane key itself, `[format] enforce`.
- Error positions from the Java harness's model refer to its internal translated text, not your
  file (`docs/manifest.md`, "The Java pack's edge").

## Kotlin compiler plugins

`[[java.kotlin-plugins]]` names a plugin the Kotlin compiles load, one table each:

```toml
[[java.kotlin-plugins]]
id = "org.jetbrains.kotlin.allopen"
coordinate = "org.jetbrains.kotlin:kotlin-allopen-compiler-plugin-embeddable"
options = ["annotation=jakarta.persistence.Entity"]
```

| Key | What |
|---|---|
| `coordinate` | `group:artifact`, at the project's Kotlin version, or `group:artifact:version` |
| `id` | The compiler plugin's id, which its options are given under (default: the artifact) |
| `options` | `key=value` each, as `kotlinc -P plugin:<id>:<key>=<value>` takes them |

`jk lock` pins each jar by its digest. The usual ones, all of group `org.jetbrains.kotlin`:

| Gradle plugin | `id` | Artifact |
|---|---|---|
| `plugin.serialization` | `org.jetbrains.kotlinx.serialization` | `kotlin-serialization-compiler-plugin-embeddable` |
| `plugin.allopen`, `plugin.spring` | `org.jetbrains.kotlin.allopen` | `kotlin-allopen-compiler-plugin-embeddable` (Spring: `preset=spring`) |
| `plugin.noarg`, `plugin.jpa` | `org.jetbrains.kotlin.noarg` | `kotlin-noarg-compiler-plugin-embeddable` (JPA: `preset=jpa`) |

`[java.spring-boot]` brings the Spring preset, and the JPA one where the persistence API is a
dependency. `jk import` writes the plugins a Gradle build applies, with the annotations of its
`allOpen { }` and `noArg { }`.

## The Kotlin library

`jk lock` gives a module that names `kotlin` in `[java]` the `kotlin-stdlib` of that compiler, whatever version the
module or a BOM declares. A module with Kotlin sources that names none compiles with jk's own Kotlin and keeps the
library it declares or a dependency brings; jk then compiles for that library's API. `jk lock` and the build refuse
such a module, with the `kotlin` to write, when it has no `kotlin-stdlib` on its class path, or one older than the
compiler still takes (2.2 for Kotlin 2.5, 2.0 for 2.4). A module with `[java.intellij]` may have none: the platform
brings the IDE's own.

## Kotlin compiler arguments

`[java.kotlinc] args` gives the module's Kotlin compiles arguments as `kotlinc` takes them, the
counterpart of `[java.javac] args`:

```toml
[java.kotlinc]
args = ["-opt-in=kotlin.contracts.ExperimentalContracts", "-Werror", "-progressive"]

[java.kotlinc.test]            # optional: the tests' own list, in place of the one above
args = ["-opt-in=kotlin.time.ExperimentalTime"]

[profiles.ci.java]
kotlinc = ["-Werror"]          # with --profile ci, ahead of the module's
```

The list is a module's own; the workspace root's is not inherited (a root profile is). An option with a
value is one entry (`-opt-in=X`) or two (`"-language-version", "2.3"`). A change compiles
the Kotlin again. A KSP round reads the sources at the list's `-language-version` and `-api-version`, and
takes its `-jvm-default`; KSP has no argument for an opt-in or a language feature. jk's own build scripts
do not take the list.

An argument that the module's Kotlin does not know is named in the compiler's words: a warning for an
`-X` flag, an error with `-Werror` or for any other.

`jk.toml` refuses the arguments jk sets itself:

| Argument | Instead |
|---|---|
| `-jvm-target` | `[java] version` |
| `-jdk-home` | `[java] jdk` |
| `-kotlin-home`, `-no-stdlib` | `[java] kotlin`, whose library is on the class path |
| `-classpath`, `-cp` | `[java.dependencies]` |
| `-module-name` | the module's `name` |
| `-Xplugin`, `-Xcompiler-plugin`, `-P` | `[[java.kotlin-plugins]]` |
| `-Xjava-source-roots` | `[java.build] extra-src` |
| `-include-runtime` | `[java.application] assembly` |
| `-d`, `-Xfriend-paths` | nothing: jk says where classes go, and the tests see `internal` declarations |
| `-script`, `-expression`, `-Xrepl`, `-version`, `-help`, `@file` | nothing: they compile no module, or hide the arguments in a file |

`jk import` writes a Gradle build's `compilerOptions` (`freeCompilerArgs`, `optIn`, `progressiveMode`,
`allWarningsAsErrors`, `extraWarnings`, `languageVersion`, `apiVersion`, `javaParameters`, `jvmDefault`), the source
sets' `languageSettings` and the older `kotlinOptions`, and the `<args>`, `<languageVersion>`, `<apiVersion>`,
`<javaParameters>` and `<nowarn>` of Maven's `kotlin-maven-plugin`, each to the compile they are of. Its report names
what it leaves out: an argument of the table above, a path on this machine, a language version the
compiler no longer takes, and `-Werror` where jk compiles with another Kotlin, whose warnings differ.
