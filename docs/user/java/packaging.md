# Packaging and publishing

The Java harness plans these with the old jk's own packaging code, run on its `javac` worker
(`packs/java/DESIGN.md`). Each verb takes `-m` members and `-p` profile.

## What a build makes

| Output | When | Test |
|---|---|---|
| The jar and its POM | Every build | `TestJavaShip` |
| The `-sources` jar | A library, in every build | `TestJavaShip` |
| The javadoc jar | `[java] javadoc = true`, or under `jk publish` | `TestJavaShip` |
| The fat jar (`-all.jar`) | `[java.application] assembly` | `TestJavaAppOutputs` |
| The lib-dir layout and its `.zip` | `[java.application] lib-dir` | `TestJavaAppOutputs` |
| A jlink runtime image and its archive | `[java.jlink]` (linked, trained, started) | `TestJavaAppOutputs` |
| A war | `[java.war]` | `TestJavaWar` |

Each is a cached action: a second build replays them.

## Output names: a snapshot unless it is a release

Every build but a release is a snapshot of the next release, as in the Java-only jk since 0.52:
its outputs carry the declared version plus `-SNAPSHOT` (`app-1.4.7-SNAPSHOT.jar`,
`app-1.4.7-SNAPSHOT-all.jar`, `-sources`, `-javadoc`, the POM, the war, the lib-dir archive, the
plugin zip, a packager's jar, the image's default tag), and so do a filtered resource's
`${project.version}` and a sibling's edge onto it in a POM. A version that already ends in
`-SNAPSHOT` is used as written. `jk.toml` and the lock keep the declared version.

A **release build** ships the declared version (`app-1.4.7.jar`):

| The tree (at `version = "1.4.7"`) | A build writes |
|---|---|
| any commit but the release tag | `app-1.4.7-SNAPSHOT.jar` |
| a clean checkout of `v1.4.7` (`[release] tag`, annotated or lightweight; untracked files count as a change) | `app-1.4.7.jar`, and the build says `Release 1.4.7 (tag v1.4.7)` |
| `v1.4.7` with a change | `app-1.4.7-SNAPSHOT.jar`, and a note that the tree differs from the tag |
| no git (a source archive) | `app-1.4.7-SNAPSHOT.jar`; `jk publish` and `jk release` ship `app-1.4.7.jar` |

`jk release` builds and installs the version it is about to tag as the release. `jk publish` inside
git uploads only a release: on any other tree it refuses before building and says why (`HEAD
carries no tag v1.4.7, so this is a snapshot; publish from a clean checkout of v1.4.7`). jkd decides
which kind a build is (the tag is read from the refs; only a HEAD at the tag pays for `git
status`), and the harness names the outputs. A release build and a snapshot build never restore
each other's outputs: an action's key covers where its outputs go. `TestJavaSnapshotNames`,
`TestJavaRelease`, `internal/releasetree`.

## Verbs

| Verb | What | Test |
|---|---|---|
| `jk install` (`-S` skips tests) | Build, test, and install (as `<version>-SNAPSHOT` unless the tree is a release) into the Maven local repository (`JK_M2_LOCAL`, `settings.xml`, else `~/.m2/repository`) under jk's slot policy: a release with other bytes, or one another tool wrote, is refused; a jk-written snapshot is replaced. MCP `build(kind=install)` | `TestJavaShip` |
| `jk publish` (`-R <name\|url\|central>`, `-s` allow snapshot, `-U` dry run, `-S`) | Build, test and publish to a Maven repository, or Central (a bundle, then the Central Portal upload; `[java.publish] hold = true` stops at validated; a run cut short leaves its deployment on record, and the next publish of the same files takes it up). Signed with GPG over `[publish] key-file`, the passphrase from `JK_GPG_PASSPHRASE`. An SBOM pair and signed SLSA provenance ride beside the jar. MCP `publish()`\* is a dry run unless `upload=true` | `TestJavaShip`, `TestJavaCentralPortal` |
| `jk docs` (alias `jk javadoc`) | The API documentation archive of every library, no tests | `TestJavaDocsVerb` |
| `jk assemble` (`--fat`, `--minified`) | One bundled archive of every runtime dependency; `--minified` also shrinks it (R8) and leaves the keep rules it ran with beside the jar (`…-min-keep.pro`), and with `obfuscate` the map of names (`…-min-mapping.txt`) | `TestJavaAssemble`, `TestJavaMinified` |
| `jk native` | The native executable of every program asked for, with GraalVM `native-image` (**The GraalVM**, below). Takes GraalVM's reachability metadata for the runtime packages and what the member's framework needs (Micronaut's: its options and the application's own resources), then `[java.native] args`. For a Spring Boot application it runs Spring's ahead-of-time step first (below). Refused for Grails, Quarkus and JavaFX applications. A program needs no `[java.native]` table; its libraries ship inside it. A library alone, or nothing runnable, fails naming what to set; `[java.native] enabled = false` leaves a program out. Minutes and gigabytes | `TestJavaNativeWorkspace`, `TestJavaNativeSpringBoot`, `TestJavaNativeFindsGraalVM`, `TestJavaNativeImage` (opt-in) |
| `jk image` (`-T` main, `-U` registry, `-W` tag, `-Z` tarball, `-X` engine) | A container image ([images](../images.md)): pushed, loaded into a local engine, or written as an archive. No Docker is needed. In a workspace, one per member that is a program; the libraries ship inside them. With no program it fails, naming the members. The program runs as `java -jar` in `/app`, its libraries in layers of their own. A Spring Boot member's image holds its runtime jars and a jar of its classes, whose manifest has `[java.manifest]`'s attributes, not the boot jar. `[java.image] aot-cache = true` (off by default, and in every `jk new` project) trains a startup cache with the base's JVM, for a faster start; that runs the program, so off Linux, or for another architecture, it needs a container engine (docker, podman, nerdctl), and without one the image fails | `TestJavaImage`, `TestJavaImageWorkspace`, `TestJavaImageAotCache`, `TestJavaPluginSpringBoot` (loopback registry) |
| `jk release` (`--major\|--minor\|--patch`, `--publish ci\|local\|none`, `--no-push`, `--dry-run`, `--undo`) | Build, test and install the declared version, tag it, move `jk.toml` to the next version in its own commit after relocking, push, and publish when this machine publishes. A step that fails, or Ctrl-C before the commit, takes back what jk wrote and leaves what you did. A `jk-lock.toml` that does not parse stops it before anything is installed or published, with git or without. Where git itself fails meanwhile, it says so and `--undo` finishes. `--undo` takes back a release `jk release` cut in this checkout and neither pushed nor began to upload, or one a kill cut off | `TestJavaRelease`, `TestJavaReleaseCutOff` (throwaway git repositories, a loopback repository, a fake Portal) |

\* off the default MCP list.

`install`, `publish`, `docs`, `assemble`, `native` and `image` fail (exit 2) and run nothing when no
member asked for has anything to make (a Go or a Node member, a library for `image`), and the
error names the members. Where some members make theirs, the ones no pack makes any for are named in
a notice.

No other verb builds a native executable, whatever `[java.native]` says: `jk build` and `jk assemble`
make the jars, `jk publish` and `jk release` ship the jars and the POM. The table sets the image's
`main`, `name`, `args` and `graal`, and has the lock pin the release of GraalVM's reachability metadata
(`metadata-repository`, the newest by default); a program without the table is built with the newest
release there is on the day.

**The GraalVM.** Only the image is linked with it: the module compiles, tests and runs on the
project's own JDK, and those results stay cached when the GraalVM changes. `jk native` takes the
first of these that has `native-image` and serves: the module's JDK, your shell's `GRAALVM_HOME`,
its `PATH`, a GraalVM installed where jk looks for JDKs, and else a download into jk's own store.
`[java.native] graal` says which, in the `jdk` table's keys:

```toml
[java.native]
graal = { vendor = "graalvm-ce", version = "25", required = true }
```

`version` is a major, an exact build or, with `required`, a floor within one major (`">=25.0.2"`).
Without `required` the table is a suggestion, so another GraalVM at hand serves; with it nothing else
does, and what your shell names is passed over with a warning. With no table jk downloads GraalVM
Community (`graalvm-ce`). Oracle's (`graalvm`) comes under a licence of its own, so jk downloads it
only where the table names it. A GraalVM must be of the code's Java level or later. Offline, or
under `toolchain-download = false`, `jk native` fails before anything compiles and says what to
install. A version manager's shim is passed over: jk cannot tell which GraalVM it runs. `jk
activate` sets `GRAALVM_HOME` by the same table, and `jk toolchain list` shows which JDKs have
`native-image`. `jk native -v` names the GraalVM each image is linked with. Tests:
`TestJavaNativeGraalVM`, `TestJavaNativeFindsGraalVM`.

**Spring Boot.** An image cannot start without the output of Spring's ahead-of-time step, so `jk
native` runs it (`spring-aot`) on the main class path, compiles what it generates and puts that
ahead of the program's classes. It is run for the main class the image starts: `[java.native] main`,
else `[java.application] main`, else, as for the boot jar and `jk image`, the one class with a main
method. It reads the application's bean definitions without starting it: a wrong definition fails
there, with Spring's own error. The step is cached and runs again when a class, a dependency, the
JDK, or an `application*.properties`, `.xml`, `.yml` or `.yaml` in the module's directory or
anything under its `config/` changes. It does not see other files the context reads, such as one
named by `spring.config.import`, `spring.config.location` or `spring.config.additional-location`,
nor variables: after changing one of those, run `jk native --redo`. Profiles are fixed at this step,
by `[java.spring-boot] aot-args = ["--spring.profiles.active=prod"]`; `aot-jvm-args` are its JVM's
flags. `aot = false` refuses the image. No other verb runs the step: the boot jar, `jk run` and `jk
image` start on a JVM without its output, and warn if the table says `aot = true`.

The boot jar holds the tools that the release has: `java -Djarmode=tools -jar app.jar` from Spring Boot 3.3,
`-Djarmode=layertools` from 2.3 to 3.2, none before. `[java.spring-boot] include-tools = false` leaves
them out. `jk image` does not need them.

With `[java.war]` the war is Boot's too: `java -jar app.war` starts it, and a servlet container takes it.
What is provided is in its `WEB-INF/lib-provided` ([dependencies.md](dependencies.md)). `[java.spring-boot]
exclude = ["org.projectlombok:lombok"]` leaves packages out of the jar, war and image, as `<excludes>` does in
Boot's Maven plugin; `jk import` writes it from there.

What Spring Boot has for development is not shipped, though it is among the runtime dependencies
(where `jk import` of a Maven project puts it): `spring-boot-devtools`, and jars whose manifest says
they are an annotation processor, a starter without code or a development tool. The boot jar, the
image, the native executable and the ahead-of-time step are all without them.
`spring-boot-docker-compose` stays in the boot jar, since `jk run` starts that jar and the module
starts the services of the project's `compose.yaml`; the others are without it. A native executable has no manifest, so
`Package.getImplementationVersion()` is null there.

Where `jk publish` sends: `--repository`, else `[java.publish] repository`: `central`, a URL, or a
`[java.repositories]` entry's `publish-url`, else its `url`. The entry is the member's or the workspace
root's, never another member's; where both write the name, the member's `publish-url` wins. A declared `-SNAPSHOT` version needs `--allow-snapshot`.
A URL with a query (`?token=…`) or a `#fragment` is refused: a file below it cannot have one.
`[publish] skip = true` plans nothing. Central needs signing and a key.

The POM declares each dependency in its own scope (export and main as compile) with its `optional`
and `exclude`, at the version the project's own class path has; what an annotation processor runs on,
at another version perhaps, is never in it. The lock's runtime closure and the BOMs (the
workspace root's first) go under `<dependencyManagement>`. In a workspace a `workspace = true`
reference is written as the catalog's coordinate or the sibling's, at the sibling's version. A test
edge onto a member `[publish] skip = true` keeps back is left out; a main, export or runtime edge
onto one refuses `jk install` and `jk publish` for the member that has it (`MembersTest`,
`ShippingTest`, `TestJavaCentralPortalWorkspacePom`). Logins come from `jk repo
login` ([dependencies.md](dependencies.md)); the worker never sees them, but it
reads a bucket's keys, since it signs with them.

The library of the language that a module's main classes are written in (`kotlin-stdlib`, `groovy`,
`scala3-library_3`), which jk puts on the class path unasked, is a compile dependency of the POM at the
locked version, as the Kotlin Gradle plugin writes it. One that `jk.toml` declares stays in its own table's
scope (`TestJavaConsumersOfLanguageLibraries`).

What `jk install` and `jk publish` send out for a Spring Boot, Grails or Quarkus application, or an
IntelliJ plugin, is the program under the plain coordinate. It is no library: its classes are under
`BOOT-INF/`, or not in the jar at all. Both verbs say so, as a warning when the POM of a library member
of the workspace names it. Inside the workspace the members that depend on such a member get a plain
jar of its classes and resources (`target/library/`), in whatever they run or ship
(`TestJavaSpringBootMemberIsALibraryToOthers`, `TestJavaQuarkusMemberIsALibraryToOthers`).

A repository may be a bucket: `s3://<bucket>/<path>` (S3, or a store that speaks it, by `endpoint`) or
`gs://<bucket>/<path>`. The request is signed with `access-key`, `secret-key` and, on S3,
`session-token` and `region`, from `[repositories.<name>]` of `~/.jk/config.toml` or the project's
`[java.repositories.<name>]` as `${JK_REPO_<NAME>_…}` references; for `s3` without an `endpoint` also
from the shell's `AWS_*` or `~/.aws`. For `gs` they are an HMAC key. The keys need to read, write and
list there.

- No file of a published version is ever replaced: the store itself refuses the write. The same bytes
  again are already there; other bytes end the publish. A store that ignores such conditions is
  refused before anything is published to it.
- The POM goes last, so a publish that was cut short is no version yet. Run it again to finish it.
- S3 takes at most 5 GiB in a file: a larger one is refused before anything is sent.

`jk verify` rebuilds a scratch copy with every action redone and compares the packaged outputs by
digest (`TestJavaVerify`).

## What is missing

- **Sigstore**: no keyless signing. `jk image --sigstore` is refused.
- `jk install --destination jk` and launcher shims are not done.
- Native image: no heap retries; running with the reachability metadata flags is not done.
- Images: no Dockerfile images.
- `jk release` does not infer a local publish and does not check a remote claim. It and the Portal
  upload were tested only against fakes.
- `jk verify` may refresh your cache records with the rebuild's.
- Spring Boot's boot jar holds none of the ahead-of-time output `aot = true` asks for (warned).
- Publishing was tested only against loopback repositories and a fake Central Portal, never a
  real one.
