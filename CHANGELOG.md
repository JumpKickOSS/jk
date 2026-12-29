# Changelog

One `## <version>` section per release, newest first, written before the tag is pushed. The
release build refuses a version with no section here (`scripts/release/build.sh`), and the
GitHub release's notes are that section (`scripts/release/publish.sh`). What is not released yet is
under `## Unreleased`, which the commit that sets the version renames.
- **What jk runs as an annotation processor runs in an exported build.** `jk export gradle` and `jk export maven` wrote the
  processor tables alone, so Lombok as a provided dependency, AutoService or MapStruct on the class path did not run under
  Gradle, nor under Maven on JDK 23 or later. Both do now, on every JDK, and keep `-proc:none`, `inherit = false`, the tests'
  own `[java.javac.test]`, and KSP under Gradle. A KSP processor under Maven is named as left out. A library in two scopes is
  written once in the POM: Maven read the last, and main sources did not compile where that was the tests'.
- **A library whose jar only its Gradle module file names has its jar.** Some Kotlin and Spring Boot libraries publish
  `name-1.0-plain.jar` and no `name-1.0.jar`; the lock had a row without a file and the build failed on missing
  classes. In every scope, brought by another library too, with a checksum. Run `jk lock` where a project has one.
- **A BOM gives its parent's versions.** An `import` of a POM that is no BOM but whose parent manages versions, such as
  `sentinel-core`, gives those of its own version, as in Maven; jk used older ones. Run `jk lock` where a project has such a BOM.
- **`jk import` writes only what jk reads.** An `<annotationProcessorPaths>` entry with no version anywhere was written as
  `=unresolved`, and a front end in a Maven build with a `[java]` table that a front end may not have: both stopped the next
  `jk lock`. The first is left out and named, and the import reads what it wrote and reports a file jk would refuse.
- **More that an import keeps or says**: PMD older than 6 becomes PMD 7, as 6 did; heap, JVM arguments, system
  properties, environment and tags of Gradle's `integrationTest` task are its suite's settings; gRPC stubs generated for the tests
  alone; versions that `consistent-versions` gives from the root project; and no more row about `testFixtures` in Kotlin that
  were imported.

## 0.75.1

**After installing**, in this order:

- **Delete what earlier builds left:** `jk daemon stop`, then delete `~/.jk/cache`, `~/.jk/journal`, `~/.jk/store/templates` and each
  project's `target`. Results that lost generated classes are in the cache, and a login or a `.env` key of several
  lines may stand in the other three. If a build printed such a key, replace it.
- **In each project** run `jk lock` and commit `jk-lock.toml`. In `[guards] extends` of `jk-guards.toml`, delete the version
  after a starter guard pack's name first.
- **Import again** a project that came from Maven or Gradle, and look in its `jk.toml` for a password that the Gradle build held.
- **Publish or install again** libraries made with an annotation processor, and Kotlin, Groovy and Scala libraries.
- **Run `jk daemon install-service` again** if the service was installed from a shell with proxy or cache variables set.
- **Now refused:** Kotlin before 2.4.10, Groovy before 5.0 and Scala before 3.1.2; `-s <suite>` of which no test ran; a
  `[java.application] main` that no class has; `bun --watch` and a plain `node --watch` as a `test` script.
- **Runs more than before:** the tests of a Node package with only a `test:unit` script, and `src/integrationTest` and folders like it with
  `jk test -A`. Go executables are shared between folders only with `[go] trimpath = true`.

**Known gaps.**

- **React Router:** a page that `routes.ts` names outside `app/routes/` is called unused, and `jk code delete` removes it.
- **Nuxt:** moving a component to another folder changes its tag. Its uses in templates stay as they were, and jk does not say so.
- **Vue:** the move of a `.vue` file that is imported through an alias (`@/`) is refused.
- **Tests on JDK 17 to 21 that use a socket which is closed or not connected** can see another exception than without jk, such as a
  `NullPointerException` for `NotYetConnectedException`. JDK 22 and newer are right.
- **`jk import` of a Maven build** can leave out a version that an inner BOM sets: compare the versions of a program you ship.
- **Kotlin members compile in full** after an edit to a declaration they read from Java, which takes some seconds more in a large one.

**What changed.**

- **A `test` script that would watch ends after one run.** With `"test": "vitest"` and Vitest 0.34 to 3.0, `jk test` hung without a
  word. Vitest, Jest, Mocha, `node --test` and `ng test` are told not to watch, whatever the script or its configuration says, and
  the tests still see no `CI` that you did not set. `bun --watch` and a plain `node --watch` cannot be told, and are refused. Plain
  output says every minute that tests which write nothing are still running.
- **A test runner that cannot start is shown in its own words.** A missing `jest-environment-jsdom`, a setup file that is not there and
  "No tests found" were reported as "something they ran exits the process". That is said now only where a file of yours calls
  `process.exit`, with the file's name.
- **Vue templates are read whole, with every vue-tsc from 2.0.24 to 3.4.** With an older one, and after some edits with
  a newer one, `usages` missed uses in templates and called itself complete, and a rename or delete went by that. Props, events, slots
  and `v-model` are declarations with uses now, in script setup and in the options API; a rename edits `sub-title` for
  `subTitle` and `:label` with no value. Where a template cannot be read (`lang="pug"`, `src=`), the answer is not complete.
- **A TypeScript file follows the declarations of a sibling package's new build.** When only those changed, jk kept what it had
  read of the files that use them: an error that was gone, or a use that was missing, and a rename was refused by it.
- **What a framework calls by convention is not unused.** `GET` of a route file, `load`, `metadata`, a page's default export
  (Next, SvelteKit, Nuxt, React Router and Remix, Astro) and a tool's configuration (`vite.config.ts`): `usages` said
  "Nothing uses it" and a delete went through. The answer names the framework now, a delete and a change of parameters are refused,
  and so is a rename of what goes by its name.
- **`.gitignore` files above a project count**, up to the top of the Git checkout: a web app below it had its built `dist/`
  read as source.
- **A C compiler's warning in a Go build is no error.** `go-sqlite3` gave "error: warning: …" in a build that passed.
- **`jk code rename --help` offers no rename of a package**, which there is not. A Go import path names its package for
  `jk code usages`, and `rename` of one gives the call that moves its files.
- **A change of parameters reaches every implementation in TypeScript.** `jk code signature Mailer.send subject to body` left
  `const m: Mailer = { send(to, subject, body) { … } }` as it was and said "Nothing is left", though the compiler accepts
  the swapped strings. Objects written for the type are edited wherever they stand, classes inside functions too; a class or
  an object that only fits the type is named under "Not done". Rename and delete know classes inside functions now.
- **Svelte, Astro, MDX and HTML files count.** jk does not read the code in them, and `usages` said "Nothing uses it", a rename
  "Nothing is left", and a delete went through, while such a file used the name. Every answer now names the files and lines
  that write it, without `-v`, in `-O jsonl` (`elsewhere`) and over MCP; a delete is refused. Prose does not count.
- **A create-vue app's tests run.** Its script is `test:unit`, not `test`, and `jk test` said "No tests to run" and passed. jk runs
  `test:unit` where there is no `test` and a runner jk knows is in it. For other names, a warning gives the scripts that look like tests
  and the setting, `[node] test = "…"`, which is now in the docs. Expect such an app's `jk build` to run tests that it did not run before.
- **Moving a TypeScript file edits more of what names it**: `new URL("./job.ts", import.meta.url)`, also as `./job.js`, `vi.mock` and
  `jest.mock`, and the imports of a `.vue` file through an alias of a referenced `tsconfig` (`@/`), which had the move refused.
  So are tests, scripts and configurations that no `tsconfig.json` includes. An `import.meta.glob` that no longer takes the file is listed.
- **A renamed or moved Java class takes `jk.toml` with it.** `jk code rename Main Launch` left `[java.application] main = "…Main"`, the
  build passed and `jk run` died. Every string under `[java]` that names the class follows, in the member, the workspace's root and
  the members that name it, also after a move of the file (`MainKt` too) or of `main` itself; a delete of a named class is refused.
- **`jk build` and `jk test` fail when `[java.application] main` names a class that nothing has**, neither the project nor its runtime class path.
- **The build that checks an edit runs no tests in Node, Maven and Gradle projects**, as its answer says. It ran them all and said
  "Tests not run". Maven and Gradle still compile them.
- **Your `MAVEN_OPTS` and `GRADLE_OPTS` add to jk's.** With one set, Maven's or Gradle's output was not in UTF-8 unless the
  locale is, so a secret with an accent in it was not masked in what jk keeps. An option you give twice is yours.
- **Types that only JSDoc names are used.** `jk code usages` of a type said "Nothing uses it" when only a JavaScript file's `@type`
  or `@param` named it, with TypeScript 5 and 6; a rename edits them.
- **SQL: the columns in a partial index's `WHERE`, an index's expression, a `CHECK`, a default and a generated column** are listed
  as uses.
- **`jk test` in a Go module without test files** says "No tests to run", not "Tests passed".
- **What annotation processors generate follows every edit.** MapStruct's mappers kept the fields and getters of nested
  types as they were before the edit, and Dagger's factories the old constructor: a green build ended in
  `NoSuchMethodError`. Files are generated again when any type that the processor could read behind them
  changes, in the module, in a library or in another member (whose private fields and methods do not count). Lombok
  alone costs nothing more. Nothing has to be deleted: this release takes no compile that an earlier one kept.
- **Kotlin classes follow every change of what they read.** Kotlin's incremental compiler misses uses that do not write a
  member's name: after `getV()` of a Java class in another member became `long`, a Kotlin `b.v` kept calling the old one, and a
  green build ended in `NoSuchMethodError`. A changed declaration of a Java or Groovy class, or of a Kotlin interface or
  annotation, now compiles the Kotlin members that read it in full; a changed method body still compiles nothing more. Nothing
  has to be deleted.
- **`jk build -F` replaces what the cache held.** When the forced run failed, the next plain build took the older result from
  the cache and passed. It runs again now, in every language, until it succeeds.
- **Many Kotlin, Groovy or Scala versions in one build no longer run the compiler's process out of memory.** Compilers that were let go
  stay in memory, and after dozens of builds a compile failed. The process is replaced between two compiles before that.
- **`openapi` no longer compiles the generator's own tests into your code.** The generators for Java wrote them beside the sources.
- **A new class that takes the place of another by its name compiles its users again**: an `Integer` of your own beside
  code that meant Java's stayed out of it until a full build.
- **Tests in a folder that `extra-src` names run.** jk took `src/unit/java`, as an import of a Maven or Gradle build
  writes it, for a suite of its own, and a plain `jk test` left it out. Such a folder is no suite now, and its Kotlin,
  Groovy and Scala are compiled too where it lies in the member.
- **`src/integrationTest`, `src/functionalTest` and `src/smokeTest` are test suites.** Suite names may hold capitals and
  `_`; until now such a folder was passed over without a word, by `-A` too, and `[test.suites.smokeTest]` was
  refused. Tests in a folder of `src` that nothing runs are a warning, and so is Gradle's `src/testFixtures` until
  `[java.test] fixtures` names it. Android's `src/androidTest` is no suite: its tests need a device.
- **Suites in Kotlin, Groovy and Scala run.** `jk test -s e2e` said "Tests passed" of `src/e2e/kotlin` and had compiled
  nothing. A run that names a suite of which no test ran now fails, as `-S` does. Run `jk lock` where such a
  suite is the module's only code in its language.
- **JUnit 3 and 4 tests run wherever JUnit 4 comes from.** Beside Jupiter, the tests on a JUnit 4 that only a
  library brings (guava-testlib in Commons Collections) were left out with a warning; Surefire 3.6 runs them. Run
  `jk lock` to have them. A JUnit older than 4.12 that a library or a managed version holds (`json-simple` brings
  4.10) gets no Vintage, which refuses it, and Jupiter's and TestNG's tests run as before.
- **A member's folder may have a space in its name.** The build stopped at "want one word".
- **A member inside another member is its own alone.** In a workspace with `shop` and `shop/core`, jk compiled
  `shop/core/src` as a test suite of `shop`, without `core`'s dependencies, or as `shop`'s own source where it lay
  under `src`. This holds for workspaces written by hand too, and needs no new import.
- **`jk import` keeps every annotation processor that the build ran.** A POM with Lombok and AutoService, or Spring's
  configuration processor, as plain dependencies got a table of the names jk knew, and the others stopped without a word:
  no `META-INF/services`, no `spring-configuration-metadata.json`, a green build. jk now finds them on the class
  path, as Maven does. A Gradle build gets what `annotationProcessor` and `testAnnotationProcessor` hold, whatever
  configuration gives it, and no processor that is on the class path alone. `<annotationProcessors>`,
  `maven.compiler.proc` and kapt's processors are read too. Import again if you use more than one processor.
- **A module's tests jar asked for by classifier is its tests.** `<classifier>tests</classifier>` on a module of the
  build (feign), and in Gradle a configuration that holds the jar of its tests, became the module's own classes. Another
  classifier of a module has a row in the report.
- **More imported builds lock and compile.** From Gradle: JUnit below 4.12 is raised, as from Maven (eureka); `groovy-all` is
  the build's Groovy, with no second one beside it; a dynamic version that a platform raises is written as what Gradle
  resolved (zuul); a level below 8 is written as 8, with a row (hamkrest). From Maven: the one schema that
  `jaxb2-maven-plugin` names is `[java.jaxb] src`, which takes a file now.
- **Kotlin and Groovy see the Java of `extra-src`.** It was compiled after them: "Unresolved reference". KSP reads it too,
  and other processors run over the Java that a KSP processor writes.
- **`jk import` keeps the exclusions that a build manages.** Those of a `<dependencyManagement>` entry without a version, and
  of Gradle's `dependencyManagement { }`, were a line of the report, so a Spring Boot application on Log4j had Logback beside
  it. They are in `[java.managed-dependencies]` now, where an entry may say `exclude` alone, and hold in the tests too. A
  version that the build sets over its BOM's keeps the BOM's exclusions. Import again, or add the entry.
- **An import raises a JUnit 4 older than 4.12 that a library or a BOM holds**, where the tests use it: without that nothing
  runs them. An import whose lock is refused says so, with the reason.
- **The advice for an old Lombok works.** jk compiles with its own JDK's javac whatever `[java] jdk` names, so the row asks for
  Lombok 1.18.40 or later. A Lombok that a BOM holds too old has the row as well.
- **`jk import` keeps source and test folders outside the module.** A `<sourceDirectory>`,
  `<testSourceDirectory>` or Gradle `srcDirs` such as `../src` (kryo) was dropped, the tests without a word. It is now
  `extra-src`, and Gradle's other source and resource folders inside the project are written too. What `jk.toml`
  cannot name is an error in the report, which says what is left out: resources and a web application outside the
  module, Kotlin, Groovy or Scala in a folder of its own, a folder outside the project. Import again if your build names
  such folders, or if its report said "outside JumpKick's layout".
- **More Gradle builds import.** `jk import build.gradle` works beside a `package.json`. A build that runs its projects
  in parallel no longer fails now and then with `"this.value" is null` (kotlin-faker), and one that disables its tasks is
  read. Another project's test classes (`sourceSets.test.output`) are a dependency on its tests.
- **What a Gradle war or Boot jar leaves out is said**: `exclude` at any level, a filtered `classpath`, and manifest
  attributes of its own, as are excludes of resources. The war's attributes are written where the jar has none.
  Rows no longer say that an exclude was lost, beside the dependency-management plugin, when it was not.
  Import again if your war sets manifest attributes of its own.
- **`jk import` of a Gradle build keeps what the build leaves out.** `exclude` on a configuration, or on all of them, and
  `exclude` and `transitive = false` on a project dependency were lost without a word: a Spring Boot
  application on Log4j2 got Logback too and did not start. They are `exclude` on the dependencies that
  bring the library.
- **A library that a program excludes stays out of its tests.** A Spring Boot application with Log4j2 in place of
  Logback had Logback back on its test class path through `spring-boot-starter-test`. It has none now, as with
  Maven, unless the tests declare it.
- **A provided dependency no longer ships what the program excludes.** A library that every shipped dependency
  excluded was in the jar when a provided one brought it too.
- **What the program excludes is still there for annotation processors.** Guava without one of its dependencies in
  `[java.dependencies]` took that library from Error Prone too, which then failed with `NoClassDefFoundError`.
- **`jk import` of a POM leaves out what Maven leaves out.** With one starter that excludes a library and a second that
  does not, Maven has none of it and jk had it in the jar. The import writes the exclusion on each dependency that
  brings the library, and names it.
- **A module's own BOM decides over the members it uses.** A member's older version was used in place of
  the BOM's, without a word, and shipped in wars and Boot jars. Of several members' versions the highest is used, not the
  first, and a member's BOM no longer holds a library below what another one needs.
- **`enforcedPlatform` in a Gradle build holds after an import.** The family it enforces came in two versions beside another
  platform. What Gradle runs at another version than its platforms give is now in `[java.managed-dependencies]`.
- **POMs with a bare `${version}` resolve**, and `${artifactId}`, `${groupId}` and `${parent.version}`, as in Maven
  (`quickcheck` 0.6). A property that nothing sets is an error that names the POM and the property; it was "Illegal
  character in path".
- **Run `jk lock` again** in a workspace where a module with a BOM uses another member, and where main excludes
  a library that a test or provided dependency brings: their locks change.
- **What else a Gradle build does to its class paths is written or named.** Versions that a lock file,
  `strictly` or `dependencyManagement { }` gives go to `[java.managed-dependencies]`. Projects replaced by
  libraries, capability conflicts, `components { }` rules, variants asked for by attribute, libraries that a plugin
  adds, and a platform of the tests alone that moves main's versions have a row in the report.
- **`applicationDefaultJvmArgs` are `[java.application] jvm-args` after an import**, the level a Kotlin test compile
  has of its own is `[java.javac.test] release`, and a module of Kotlin alone has its `jvmTarget` as `[java] version`.
- **After an import of a Gradle build the tests run on the JDK Gradle ran them on.** A toolchain, or a test task's
  `javaLauncher`, that is another than the Java level is `[java.test] jdk`, and a toolchain's vendor is in `[java] jdk`.
- **`jk export` leaves out the dependencies of features that are off**, and names them. A workspace whose root has no
  sources and shares its name with a member exports too, whatever else its `src/` holds.
- **`jk why` says when the tests have a version because main has it.**
- **A library is in the program when something that ships brings it, though a provided member brings it too.** With `api`
  as a provided member, whatever `api` depends on was taken out of `web`'s jar, war and `jk run`, also where `web`'s own
  libraries need it: `NoClassDefFoundError`. Only what you declare provided yourself, and what it alone brings, stays out.
- **An `exclude` counts on the path it is on.** What a shipped dependency excludes was in the jar when a provided one
  brought it, and what a provided one excludes was missing at run time in a few graphs. A war no longer holds the
  libraries of an optional member it leaves out. Run `jk lock` in a workspace, or where you use `exclude`.
- **`exclude` patterns meet by what they name.** With `org.slf4j:*` on one dependency and
  `org.slf4j:slf4j-log4j12` on another, the library that both leave out was in the program. Run `jk lock` where you use
  a `*`, or a library's POM does.
- **Tests run again where a build holds JUnit back under a newer BOM**, such as Jupiter 5.14.4 managed beside `junit-bom`
  6.1.3. `jk lock` failed with "junit-platform-launcher 1.14.4 does not run junit-jupiter 6.1.3".
- **A lock never lacks a row for a library that is an Android archive.** Robolectric 4.18.1 could not be built: jk said to
  run `jk lock`, without end. Dependencies of type `orbit`, `hk2-jar`, `eclipse-plugin`, `ejb` and `ejb-client` are found as
  the jars they are. Run `jk lock` if yours has an `.aar`.
- **`jk import` of a Quarkus Gradle build writes `[java.quarkus]`**, for Java and Kotlin, with the platform version
  the build resolves and its uber-jar setting. The import made a plain jar that could not run, and said
  nothing. A Quarkus older than 4 is refused in the report, as for Maven, and a Kotlin application locks after the import.
- **A Quarkus application that depends on other members of its workspace builds.** jk asked the repositories for the
  members, and the build, the tests and the image failed. A member whose CDI beans Quarkus does not see, for want of a
  `META-INF/beans.xml` or a Jandex index, is named when an injection fails.
- **The tests of several Quarkus applications in one workspace pass.** They ran at once, and each binds port 8081: "Port already
  bound". They take turns now, as under Maven and Gradle.
- **`jk import` of a Gradle build carries or names every plugin it knows.** Hibernate's enhancement, JavaFX's modules and
  Dokka 2 are imported; Spotless, JaCoCo, Grails, Spring Boot's AOT plugin, the arguments of KSP and kapt, and Kotlin for Android and
  JavaScript are said. All were passed over in silence. From Maven, build-helper's `<sources>` are read from
  the plugin's own configuration too.
- **A test method that JUnit refuses to run is a warning.** A `@Test` that returns a value, such as a Kotlin
  `fun pays() = runBlocking { … }`, or a private one was left out of a green run.
- **Cucumber scenarios run once, not twice.** jk ran the features that a `@Suite` class selects a second time by
  itself. They now run as under Maven and Gradle. Features that nothing selects no longer run, and a warning says how to
  have them run.
- **An old `kotlin-stdlib`, or none, is answered with the line to write.** In a module that names no `kotlin`, a
  library of 2.0 or 2.1, declared or brought by a dependency, failed the build with "API version 2.0 is no longer
  supported", of an argument nobody had written. With no library at all the module compiled, and its tests ended in
  `NoClassDefFoundError`. `jk lock` now says so: `Add kotlin = "2.5.0" to [java]`, which brings the library that
  goes with it. That holds for a module whose tests alone are Kotlin, which had compiled for a newer library than it
  ran on.
- **`[java.kotlinc] args` gives the Kotlin compiler arguments** (`-opt-in=…`, `-Werror`, `-progressive`), with
  `[java.kotlinc.test]` for the tests and `kotlinc` in a profile, as `[java.javac] args` does for javac. `jk import`
  writes a Gradle or Maven build's there, where it only named them and the compile failed without (moshi's
  opt-ins). An `-X` flag that Kotlin 2.4 does not know is now a warning. See `docs/user/java/manifest.md`.
- **A test run is green only when all of it ran and said that it ended.** An engine that failed
  (`parallel.strategy=fixed` without a parallelism), a listener that threw, a class passed over, or a
  shutdown before the end could leave "Tests passed" with no test run, above all where the tests are split over
  several JVMs, or only "the test JVM exited 1".
  They fail now, with the engine's reason. A Go or Jest test that exits the program with status 0 fails
  too, and failures that Maven or Gradle are set to ignore are a warning.
- **The tests run on one JUnit release.** A library that brought another version of the Platform
  (`archunit-junit5` beside Jupiter 5.10) stopped them all. Run `jk lock` to have it.
- **`jk assemble` works for a member that depends on other members.** It said that the member's own jar
  "is not planned".
- **Spring Boot 2.x and 3.0 to 3.2 build, run and make images.** jk asked for tools that came with 3.3;
  `[java.spring-boot] include-tools = false` leaves them out. Their tests run from Boot 2.6 on: they need
  Jupiter 5.8 or later. With an older one `jk test` says so before it compiles, and `jk import` in its report, with
  the version to write.
- **A Spring Boot war application serves again.** With its Tomcat declared provided, as start.spring.io writes
  it, the program of `jk run`, `jk dev` and `jk image` ended at once (0.75.0), and `java -jar` of the war found no main
  class. Boot and Grails programs now start with what is provided, and their war starts by itself, with that
  in `WEB-INF/lib-provided`, where a servlet container does not look.
- **What is optional ships where Maven ships it**: in no war of a plain module, and from Spring Boot 4 in no
  boot jar, war or image (Lombok did). `jk run` has it still.
- **The POM of a Kotlin, Groovy or Scala library names the language's library.** `jk install` and `jk publish` left out
  what jk itself puts on the class path, so programs that Maven, Gradle or jk built on the library ended in
  `NoClassDefFoundError`. Install or publish such a library again.
- **A member can depend on a Spring Boot, Grails or Quarkus application.** It got the application's packaged jar, whose
  classes no class path sees: it compiled, and then failed as it ran. It gets a plain jar of the classes, under `jk run`
  and `jk dev`, in the tests, and in every jar, war, image and native executable. `jk install` and `jk publish` still
  send out the program, and now say that it is no library.
- **A program that ends in an error says what is declared provided and so not on its class path.**
- **`jk import` writes a war that holds what the original held.** A library that the POM declares for the tests is
  no longer shipped because another one brings it (Mockito in a war), a Gradle war leaves out all that
  `providedRuntime` brings, and `<excludes>` of Boot's Maven plugin are kept. A library that jk ships
  newer than Maven did is named in the report, with both versions. Import again to have it.
- **`jk import` keeps a version that a property sets over the parent's or the BOM's.** `<tomcat.version>` or
  `<jackson-bom.version>` under `spring-boot-starter-parent`, Spring Boot's own way past a CVE, was lost without a
  word, as were `ext['tomcat.version']`, `gradle.properties` and `bomProperty` in Gradle: jk locked the version the
  property replaces. What the class path has of it is now written, and named in the report. Import again if your build
  sets one.
- **A JDK installed while the daemon runs is used** by the next build that needs one of its line. It took a restart.
- **A large step no longer stops every build on the machine while it waits.** Steps that end before it
  could start run ahead of it. A build that waits more than five seconds says for what in plain output.
- **Tests of a framework that a library brings run.** `kotlin-test-junit` or any other library that needs
  `junit:junit` or TestNG left the tests without an engine: "no tests discovered". `jk lock` now adds the
  engine from what the test class path holds, in imported and hand-written projects, and `kotlin-test`
  gets the library of the module's framework. Run `jk lock` in a project whose tests were not found.
- **Test classes no engine runs are said with the command that fixes it**, by framework:
  `Kotest (com.acme.CartSpec): jk add io.kotest:kotest-runner-junit5@5.9.1 --test`. A ScalaTest class no engine
  runs now fails the run, which was green.
- **`jk test -I fast` no longer warns that `-S` named a class the tags leave out when nothing was named.**
  Where `-S` did name one, the warning says which class and what to do.
- **`jk import` uses your terminal's `GRADLE_USER_HOME`**, and leaves `~/.gradle` alone when it is set. The daemon
  kept the environment of the terminal that started it for imports, dependency commands, `jkx` and
  JDK discovery: `GRADLE_USER_HOME`, `M2_HOME`, `JK_REPO_<NAME>_*`, `${env.X}` in `settings.xml`, `JK_IMPORT_ENV`,
  `JK_JDK_PATHS`. They now come from the terminal that asks.
- **`jk import` raises a pin that `jk lock` would refuse.** Maven runs on the version written nearest the
  project, so a POM may name an older library than its other dependencies need, however deep the need is
  (HikariCP). The import raises it where it is written, and its report names both versions and what needs the newer.
  Import again if `jk lock` refused the project.
- **`jk import` says plainly when a build generates sources that jk does not**: the JavaCC, JFlex or other
  generator plugin, or the Gradle task, that the compile will miss, before every other row, with the table to write
  (`docs/user/java/plugins.md`). It said "not imported" among twenty rows. A Maven step that
  changes the compiled classes (AspectJ, an `exec` in the `compile` phase) is said as such too.
- **`jk import` no longer calls a version unlisted that the repository serves** (`simple-jndi` 0.11.4.1).
- **Class files among a module's resources stay in a module with annotation processors.** The compile removed
  them, so tests that read them as fixtures failed.
- **A Kotlin older than the dependencies need is answered with the version to write**: `Set kotlin = "2.4.21" in
  [java]`, with the dependency that needs it, where the error spoke of a constraint on `kotlin-stdlib` nobody had
  written. The same for `groovy` and `scala`, and for a version nobody released. `jk import` writes a Kotlin the
  build's libraries lock with: Quarkus 4 applications did not.
- **`kotlin = "abc"` is said to be no version, and `groovy = "5"` or `scala = "3"` to name no release**, with the
  range to write (`"^5"`). A dependency's version cut short that way gets the same hint.
- **Shorter errors.** A `${jar:…}` in `[java.test] jvm-args` that the tests do not have, a KSP processor whose
  service file names a missing class, and any other failure of a language pack's request are each said in a
  sentence, without the request's error code or a stack trace.
- **Secrets a build prints are masked in every file jk keeps, before it is written.** A test that printed a
  value of `.env` or a proxy's password left it in the test report under `target` or the jk home, in the
  cache and in jkd's log, where the terminal showed `***`. Captured output, the test runners' reports,
  the record of passed tests and the log now hold `***` too, and only you can read them, `jk-results.md`
  among them, on Windows also in a project outside your profile. Maven's reports in `target` are masked as
  well; Gradle's are not, since Gradle would run its tests again. A cached result whose report holds what
  is a secret now runs again. Delete `~/.jk/cache` and the projects' `target` to be rid of what was kept
  before; `docs/user/workbench.md` ("Secrets") says what is not covered.
- **A Go program built in one checkout is no longer the answer in another.** A Go executable holds the paths of
  its sources and of Go itself, and a second checkout or a teammate's machine got the first one's from the
  cache: panics, debuggers and `runtime.Caller` named files that are not there. Without `[go] trimpath = true` a
  build that makes executables, and a link, now runs again where those paths differ; with it the program holds none
  and is shared as before. Tests, vet and libraries replay in every checkout.
- **On Windows, accents in what a Java test or tool prints are read right, and a secret with accents is masked.**
  A JVM wrote its output in the Windows code page and jk read UTF-8: `café` became `caf?` in `jk details` and
  the test report, and a secret such as `Schlüssel…` stood there almost whole. The JVMs jk starts (tests, plugins,
  generators, Maven and Gradle steps, `jk dev`) now write UTF-8. The default charset your tests see is as it was,
  and `-Dstdout.encoding` or `-Dsun.stdout.encoding` in `jvm-args` wins.
- **A masked secret is found in every form.** One printed as JSON in JSON, in a test's name, in a URL or in
  Java's or Go's quotes stayed readable, and a long text cut in the middle of one kept its first part.
- **A login in a repository's URL is ignored by `jk publish` too.** It said so and sent it. Use `jk repo login`, or the
  other ways `docs/user/java/dependencies.md` lists.
- **A repository that refuses jk names the login that was not sent.** With a user name and password in
  `JK_REPO_<ID>_*` or `settings.xml` and nothing that binds them to the repository, `jk publish` said that there was
  no login. It now says which one was held back and what sends it, and `jk lock` warns once, not once a file, naming the
  variables that are set. A login added after a refusal is found by the next command, not a minute later.
- **On Windows a jk home outside your profile is yours alone.** Everyone who can log in could read the history and
  change `bin\jk.exe`. The next start of the daemon closes such a home, once (some seconds for a large one).
- **A secret with a space in it is masked in a Go subtest's name**, where Go writes the space as `_`.
- **A failing parameterized test is named whole**, `p(java.lang.String).p "abc"`, not `String).p "abc"`.
- **A flaky test whose name holds a secret says that you must quarantine it by hand**; only `-O jsonl` had said
  so. `jk flaky` lists such a test once, and `jk flaky show`, `issue` and `release` find it by either name.
- **`jk self update` and `jk self rollback` name the daemons they leave on their version**: on Windows, from an
  administrator's terminal, the one the service runs.
- **Uploads to a remote cache go on after a failure.** Three in a row that failed ended them for as long as
  the daemon lived. They now pause for a minute, and the next command says so, once.
- **A failed `jk daemon install-service` leaves nothing behind**: its unit file is removed, or the one that was
  there before is put back.
- **The first test dependency no longer takes JUnit away.** In a new Java, Kotlin, Groovy or Scala project
  `jk add mockito-core --test` broke every test: jk added Jupiter only while there were no test
  dependencies. It now stays until they bring a test framework of their own, at the version a BOM
  manages. The next `jk lock` adds Jupiter to a module with test libraries and no framework; other
  locks do not change.
- **`jk test -S` selects in Kotest 6, whose engine ran every spec.** Any engine that runs more than the
  selection names is now a warning that says what ran, and so is `-S Spec#test` on a Kotest spec, which
  runs whole. A Spock feature is selected by its title.
- **JUnit 4 classes that no engine runs beside Jupiter's tests are a warning** that names them, where the run
  was green and silent. A cached run says it again.
- **Kotest 6.0 specs run.** Its engine answers no scan of the test classes, so jk passed without them, or
  said "no test engine" where there were only specs. jk asks such an engine for each class no other
  engine claims. A test class that still none claims, beside tests that ran, is a warning that names it.
- **A dependency's sources are never compiled into your classes.** `javac` takes the class path for a source
  path when it has none: a jar with a `.java` newer than its class (`guava-gwt`) put classes into the
  project's output or failed its build. `javadoc` had it too.
- **A project's own `System.LoggerFinder` and `java.util.logging.config.file` work in tests.** jk's test runner
  set up both before the project's code ran. The default time zone and the common pool are the tests' to
  set as well.
- **jk's own lint no longer fails a build with `-Werror`.** Where the compiler arguments hold it, from the
  member, a profile or a plugin, jk adds no `-Xlint` of its own.
- **A library that brings an older JUnit no longer stops the lock.** With `groovy-all` 4.0.24 and
  `junit-jupiter` 5.11.4 for the tests, all of JUnit is now 5.11.4, as under Maven; run `jk lock` to have
  it. A conflict says which version jk itself added and through which dependency it came.
- **A JUnit 4 parameterized test and a Spock feature are named as the framework names them**: `[n=2]`, not
  `%5Bn=2%5D`, and `sum of #x`, not `$spock_feature_0_0`.
- **The message about a hung test names the right setting**, `[test] idle-timeout`.
- **A Go method that satisfies an interface is no longer called unused.** Generic interfaces, interfaces
  written in place (`x.(interface{ Close() error })`) or inside a function, constraints, `error`, and
  those a library keeps to itself were not compared, so `usages` answered "Complete … Nothing uses it"
  and `delete` removed the method. All of them count now, for `rename` and `delete` too.
- **`usages` names what a method implements outside the project** (`MarshalJSON`, `String`,
  `sort.Interface`, Java's `toString`, TypeScript's `toJSON`) and does not call such an answer complete:
  code there may call it. It follows an override up every level, and says when a TypeScript member may be
  used through a type that its class fits and does not name. A Java, Kotlin or Groovy member's facts
  are new with its next build.
- **Renaming a TypeScript property renames it in what implements it, from either side:** accessors,
  parameter properties, optional members and a method written as an arrow function.
- **`usages`, `rename` and `delete` know the uses that do not write a name.** In Go, a member an embedded
  field promotes, a field set by its place or by a conversion, and a constant that later ones count from
  (`iota`) are uses. In TypeScript, a class that fits a type through a parameter property, `Partial`,
  `Pick` or a type written in a function, and members read by `o[k]`, `Object.keys`, a spread or
  `JSON.stringify`, are no longer "Nothing uses it". What only a run can tell (a struct tag, a value given
  as `any`, an interface satisfied by an embedded field) makes the answer not complete, with the reason.
- **`delete` refuses a constant whose place gives others their values**, in Go and in a TypeScript enum, and
  names them. It also refuses one name of `A, B int`, where it removed both.
- **A Go type is renamed with the fields that embed it.** Every use by the field's name failed the rename.
- **Renaming a Go interface leaves a type of its name that implements it** (`mem.File` and `afero.File`), which
  the rename took along and then failed. An example function (`ExampleLogger_Check`) is renamed with what
  it is an example of, as `go vet` asks.
- **A rename or a delete that reaches a Go module of its own below the project is checked there too.** The
  check build does not cover such a module; an error there now undoes the edit, and an answer that could
  not read it says "Not proven in" and its directory.
- **A moved Go file, package or type takes its importers in every module of the repository with it.** One in a
  module below that no build covers kept the old import and stopped compiling, and the answer said "Nothing
  is left". Every refactoring now goes through one check, which such a module is part of. A type of a
  `type ( … )` group can be moved too.
- **A Go module replaced by one that declares another path is one module.** With
  `replace ex.com/lib => ../lib`, whose `go.mod` says `ex.com/lib/v2`, `usages` and `rename` missed the
  uses under the other path, and `delete` said there was no such declaration.
- **`jk` builds a Go module that replaces a module below it with no `go.work`** (opentelemetry-go), where every
  build said "depends on trace, which is not in the plan".
- **`delete` removes the Go imports only the deleted code used**, where the build then failed and nothing was
  kept. A method that a struct embedding its type has too is no longer a use that refuses the delete, nor
  an edit that `signature` tells you to make.
- **Refactorings take the symbol ids that `jk code find` lists**, with the `#` of a type's member too.
- **`jk test --coverage` measures Go**, with `go test`'s own profile. For Node, and for Maven and Gradle
  builds through their own tool, it still does nothing, and now says so.
- **A project on TypeScript before 4.8 has type-checked answers.**
- **The queries of `.sql` files count as uses of the tables and columns they name.** An answer about a
  table or column says that queries written in code are not read, in place of "Nothing uses it".
- **A backtick in a comment no longer makes a PostgreSQL file count as MySQL.**
- **`jk code usages Render.Render` finds an interface's method that has its interface's name.**
- **`jk` just updated no longer answers "text file busy" now and then**, nor does a tool jk just
  installed: a process started while the program was written still held it for a moment.
- **"Failed to store" a dependency says why**, in place of advice about disk space.
- **Windows: the installer works in the PowerShell that Windows comes with.** Typed into a Windows
  PowerShell 5.1 window, `irm https://jumpkick.build/install.ps1 | iex` stopped with "no build for":
  another copy of the .NET type it asked for the processor answered nothing. PowerShell 7 was not
  affected, nor `jk self update`.
- **`jk toolchain ensure`, `jk toolchain home` and `jk ide --print-model` print their answer alone on a
  piped stdout.** The lines about a download they had to make were in it; they go to stderr.
- **After an update from 0.74, run `jk format` once** in a Java project that checks its format: 0.75.0's
  formatter lays out some lines, a `switch` in an assignment among them, another way.
- **`[java.nullness]` brings Error Prone 2.54.0 and NullAway 0.14.4**, which may find null errors the
  earlier ones missed. Run `jk lock` in a project with the table. Error Prone now reads its severity flags
  in the order they are written: put `-XepDisableAllChecks` before the checks you turn on.
- **A library that names a type no jar on the classpath has no longer turns incremental compiling off.**
  The IntelliJ platform's test framework is one: a module that uses it compiles only what changed.
- **An answer about a property no longer says complete when Groovy code may use it unseen.** A map
  coerced to a class and classes compiled without `invokedynamic` give uses; a property named at run
  time (`b."$name"`) is listed where the type is known, and otherwise the answer says where the use is.
  A member's facts are new with its next build.
- **`jk publish` writes to `s3://` and `gs://` repositories.** A published version is never replaced, the
  POM goes last so that a publish cut short is not offered to a resolve, and a store without conditional
  writes is refused. S3 takes files up to 5 GiB.
- **A starter guard pack is named without a version.** In a project whose `jk-guards.toml` extends one,
  delete the version: `extends = ["cc.jumpkick.guards:library"]`, then run `jk lock`. The rules are those
  of the jk that runs, so an update of jk asks for no edit any more.
- **A file's own line endings are no format finding, and `jk format` keeps them.** `CI=true jk guard`
  failed for every source in a clone whose git writes CRLF (`core.autocrlf`, usual on Windows). A file
  that mixes both gets the one most of its lines have.
- **Windows: Java projects work in a folder named with accents and other letters of the system's
  encoding.** Tests failed with "could not find or load main class", and with a jk home there no test
  ran. For a letter the encoding lacks, which `java` itself cannot read, jk names the path and the letter.
- **`jk image` of a new project needs no container engine on macOS and Windows.** Its `jk.toml` asked for
  a startup cache, which only Linux trains without one. The templates now say `aot-cache = false`; a project
  made earlier sets that itself, or keeps `true` where an engine is installed.
- **`JK_OFFLINE=1` and `JK_TOOLCHAIN_DOWNLOAD=0` count for the command that has them.** The daemon that
  such a command started refused downloads to every later command until `jk daemon stop`. A service
  installed from such a shell kept them for good: run `jk daemon install-service` again.
- **So do `HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY` and the remote cache's settings** (`JK_CACHE_REMOTE`, `off`
  too, its token and seed, `[cache] remote`). The daemon kept those it was started with: a proxy that was gone
  failed every build until `jk daemon restart`. A password in a proxy's URL is masked in what jk prints. A
  service installed from a shell with such variables still has them in its file: run
  `jk daemon install-service` again.
- **Kotlin and Groovy compiles replay in another checkout and from the remote cache,** as Java and Scala
  ones did. Their keys held the project's folder, which went to the remote cache with the record; no
  record that names a path of your machine is uploaded now.
- **`jk update` edits every member's `jk.toml` or none.** When one member's edit failed, those before it
  stayed changed with no lock to match.
- **Your own packs live in `~/.jk/local-packs`,** and no install, update or rollback changes that
  directory. An installed jk never read a pack put into `~/.jk/packs`, and an update deleted it: move
  it. Of two packs with one name neither is loaded, and jk names both.
- **A pack built for another version of jk is named as such,** with its contract version and jk's. jk
  advised `jk daemon restart`, which changed nothing. `jk pack list` and `jk doctor` say it too.
- **`--offline` names what is not on the machine.** A BOM, POM, dependency, tool, module or
  image that is not on the machine was called missing from every repository, with advice to change its
  version. jk now names it and the way out: the same command once without `--offline`. A version that an
  offline lock picks for a range is said to be the newest on this machine, not the newest there is.
- **An offline build installs Node packages offline.** `npm ci`, pnpm and Yarn could still reach the network.
  Bun has no offline setting, so its install still can.
- **Plainer messages.** A file another program holds open is named without jk's inner words around it, a
  Kotlin error gives its place once, `jk run` in a Node project says that it does not run the `start`
  script, and `jk lock` says so where a project has nothing to lock in `jk-lock.toml`.
- **`jk export maven` and `jk export gradle` write builds that work.** The JUnit and the Kotlin runtime
  that jk adds are in them, Kotlin sources compile, and the tests are the ones `jk test` runs. What an
  export leaves out is a warning that names it. A framework table's compiler options are written too
  (`-parameters`, without which a Spring Boot endpoint could not read its parameters' names, and Kotlin's
  `spring` and `jpa` plugins), Gradle's tests run the annotation processors, Groovy and Scala sources
  have their compilers (Spock specs were left out in silence), and options that open a JDK package and
  Java levels below 17 build. So do a Gradle workspace with several Kotlin members, multiplatform libraries
  (Ktor) in Maven, and a project that names no Java level. A member another pack builds and a plugin's
  own source folders (`grails-app`) are named; a Quarkus project has its Gradle plugin.
- **What an exported Maven or Gradle build packages is what jk packages.** Its fat jar has every provider of a
  service and no library's signature, which kept it from starting, and is `<name>-<version>-all.jar`
  beside the plain jar. A member has the root's repositories. Gradle keeps an `optional = true`
  dependency from dependents, holds a managed version where a library asks for a newer one, and names a
  project and its jar by the artifact, so `libs/core` and `apps/core` build side by side. Neither tool's war
  holds an optional dependency, as jk's does not, and Maven's needs no `web.xml`. The root has the version it
  declares, and one without sources may share its name with a member.
- **Every key an export leaves out is named**, `[java.test] fixtures`, repository logins and jk's own
  tables among them; what the root says is said once, not for each member.
- **A `kotlin`, `groovy` or `scala` older than jk compiles with is refused** at its line in `jk.toml`,
  with the version to write; jk used another version in silence before. The oldest are Kotlin 2.4.10,
  Groovy 5.0 and Scala 3.1.2. `jk import` writes a version jk accepts and reports the change, now for
  Groovy and Scala too, from Maven and Gradle. A Groovy that only the dependencies bring still compiles
  with a newer one, and a warning says so.
- **A failed `jk add`, `jk remove` or `jk update` leaves `jk.toml` as it was.**
- **A member that was not built no longer has a green tick,** and `jk flaky` lists only tests that passed
  and failed with nothing changed.
- **`jk new` with `-o` or `JK_OFFLINE=1` downloads nothing,** and says what it would need.
- **`jk publish` says what it sent,** and `jk publish -U` what it would send.
- **A Node test script of any shape runs as it is written.** `vitest run && tsc`, `pnpm lint && jest`:
  jk's reporter reaches the runner inside the script, not at its end, so another command of it no longer
  gets the runner's flags and fails. `jk test -S` selects within such a script; a script that sets
  `NODE_OPTIONS` itself runs whole and says that its cases are unknown. A script finds a pnpm or Yarn that
  corepack starts, and two tests of one title are two cases.
- **A test script at the root of a Node workspace runs.** It did not, so a monorepo that tests from its
  root was green with no test. One that only starts its packages' scripts (`pnpm -r test`) is left to them.
- **A Node test runner that wrote no report is named, and its cases are called unknown,** never counted as
  none. Cases of `node --test` have their file on Node 20 and 22 too, and quotes in a name are right.
- **A Node without corepack says how to get the pnpm or Yarn that `packageManager` pins:** Node 25 and
  later come without it.
- **A package manager jk does not drive is named,** with those it does (npm, pnpm, Yarn, Bun), where
  corepack's own error stood. `[node] package-manager` chooses one of them for such a project.
- **Settings of `[node]` in the root `jk.toml` of an npm, pnpm or Yarn workspace leave its members alone.**
  With `[node] build`, which jk itself proposes, the workspace became its root alone and `jk test` was
  green with the packages untested. `build`, `test` and `out` there are the root package's own, and the
  packages' tests wait for that build. `[go]` beside a `go.work` is as harmless.
- **`jk test` builds only the Node packages the tests need:** those whose tests run and what they use. A
  site with no tests was built too, and failed the run when its build did.
- **A new Vitest or Jest snapshot is written,** as when you run the script: tests see `CI` only where it is
  set. jk always set it, so a new snapshot failed.
- **Go tests see your environment, as under `go test`,** without the `CGO_ENABLED`, `GOARCH`, `CC` and other
  values jk worked out for its own builds.
- **A `GOROOT` that names another Go no longer breaks `jk test`,** which failed with "compile: version … does
  not match go tool version". Go tests run with the toolchain jk chose, and with `--offline`, `[go] cgo` and
  that choice they have jk's `GOPROXY`, `CGO_ENABLED` and `GOTOOLCHAIN` over your shell's.
- **The daemon no longer ends when a code graph is saved while facts for it arrive.** Two of its maps were
  written and read at once.
- **Moving or renaming a Go package uses the Go that jk chose,** not the first `go` on the daemon's path. With two
  installs it was refused as "does not compile here", and with no `go` on the path it could not run.
- **An ordinary value in a `.env` file is not masked any more.** `COMPOSE_PROJECT_NAME=backend` made `***`
  of paths and test names. Masked are the values of names that say so (`API_KEY`, `DB_PASSWORD`), and
  what looks like a secret under any other name: a URL's password, a private key, a token, a random string.
  Where such a value is part of a failed test's name, the command jk gives to run it again takes in the
  test's whole container, or everything, and works.
- **Renaming a type that others implement works** in every language: an override of its member was
  counted as a use the rename had lost. In Kotlin and Groovy the type is renamed in locals, type
  arguments, results and casts as well; before, the rename failed and was undone.
- **`jk code move` of an interface's static method to a class in another package** writes the `public` that
  the interface implied.
- **A failed script says its error, not the package manager's lines about it**, in the verdict, the
  results and the details.
- **A TypeScript property is no longer called complete while an object literal, or another type that fits,
  has one of its name** that the checker does not tie to it. The answer lists them, and a rename tries the
  literals with the tests.
- **Java: a test's result can no longer be lost to what tests print.** A test that printed without a
  newline, or while others printed, could take a result with it: tests were missing from a green run, a
  failure went unnamed, or a failing test was called flaky. Results have a file of their own now, and a
  run whose results do not add up fails with `java:test-results-lost`. A test that ends the test JVM with
  any status fails by name. Suites run once more.
- **Java: an annotation processor that fails to start fails every build.** Lombok too old for the JDK
  that compiles failed one build and was left out of the next, which passed and was cached. The error
  names the processor, its jar and the way out: move to a version that supports the JDK.
- **On a machine that offers the Java pack's worker one slot, a test run's output and diagnostics reach
  its report again** when another step ran beside it.
- **Invocations that share a display name are tests of their own.** With
  `@ParameterizedTest(name = "same")` an invocation that failed before one that passed read as passed on a
  rerun, and as flaky, and the others were not counted (the run did fail). They are now `same`, `same (2)`
  and so on, for every JVM test engine and in the reports of Maven and Gradle. When the call a red run
  suggests runs more than what failed, it says so.
- **A build no longer hangs when an annotation processor, or a program a plugin starts, prints to standard
  output.** jkd read the Java pack's answers there, and a print without a line end took the answer after it;
  a processor that read standard input took jkd's request. Packs now speak on a channel of their own
  (`JK_PROTOCOL_IN`, `JK_PROTOCOL_OUT`; contract `pack/4`), and a pack of your own has to be rebuilt.
- **An imported Maven or Gradle build keeps each compile's own level and options.** Gradle's
  `compileJava { options.release = 8 }` held the tests to 8 too: the tests' level is now
  `[java.javac.test] release`, and Maven's `<testSource>` and `<testTarget>` are read as well. An option
  that names a module of the project (`--add-reads`) no longer reaches the tests on the class path, where
  `-Werror` made it an error. What a source set or execution of its own asks for beyond that is said.
- **A version that a platform, rule or constraint of a Gradle build decides is imported as Gradle resolves
  it.** With any platform declared, a dependency versioned by another library's metadata was written with
  no version and `jk lock` refused it. Forced, strict and substituted versions, and ranges, are written
  as resolved, or named.
- **`jk import` reads every form of Surefire's and Failsafe's test lists**: an empty `<exclude/>`, which lost
  the nested tests, properties, `includesFile` and `excludesFile`, `<test>`, `!` and Failsafe's
  `%regex[...]`. Gradle's `include "**/*Test.*"` selects the classes it names, where none ran. A Spock
  moved to jk's Groovy brings the JUnit it needs along: under an older one no test ran.
- **A source directory is imported once.** A `src/main/java11` that the POM adds and compiles for the
  multi-release jar was written as both, and the build failed.
- **`jk export gradle` holds what a BOM manages at the lock's version.** Gradle takes a newer one that a
  library asks for: the Micronaut template got Jackson 3.2.3 where jk has 3.1.7. The processors' own
  dependencies are at the lock's versions too, in both exports.
- **`jk import` runs the tests that Maven or Gradle runs, or says which it does not.** Tests went missing
  without a word: suites that select others, invocations that share a name, source sets of their own, and
  a whole Gradle build that jk could not read, which was imported empty and passed. That last one is an
  error now. A wrapper before Gradle 7.3 runs on a JDK 8 or 11 that jk finds or fetches, a dynamic
  version (`6.+`) is written as the one Gradle resolves, tests may declare the main module again, and a
  JUnit older than Jupiter 5.8, which `jk test` cannot run, is named.
- **A provided workspace member is not shipped.** With `lib.workspace = true` under
  `[java.provided-dependencies]`, the member and everything that depends on it had `lib` and its packages at
  run time: in the assembled jar, the war, `lib/`, the image and the native executable. As in Maven, `lib` is
  now on the class paths that compile and test the member that names it, and nowhere else. A member that used
  `lib` through another one's provided dependency no longer compiles: declare it there. Run `jk lock`: packages
  that come only from a provided member are locked as `provided`.
- **`jk lock` names a dependency that a library's POM gives no version.** It was left out in silence, which
  is how the AWS SDK lost its HTTP client.
- **A development workspace member is not shipped, and a runtime one is not compiled against.** With
  `tool.workspace = true` under `[java.dev-dependencies]`, `tool` and its packages were in the jar, the war, the
  Spring Boot jar, `lib/` and the image, and on the compile and test class paths. They are now beside the program
  `jk run` and `jk dev` start and nowhere else. A member under `[java.runtime-dependencies]` was on the compile
  class path; it is now where the program and the tests run, and in what ships, as a package of that table is.
  Code that names a class of such a member no longer compiles: declare it in `[java.dependencies]`. Run
  `jk lock`: what comes only from a development member is locked as `dev`.
- **`exclude` on a workspace member works.** `lib = { workspace = true, exclude = ["org.eclipse.jetty:*"] }` left
  nothing out. It now leaves those packages out of all that comes through `lib`, for that dependent alone, and
  `jk import` writes it for a POM's `<exclusions>` between modules, which it dropped. What a main dependency
  excludes and the tests reach on a path of their own is on the tests' class path, which had lost it. Run
  `jk lock`.
- **What a workspace member ships follows every path to it.** An exclusion on one path took a package out that
  another path brings: a program lost a jar it needs. A package is now out only when every path excludes it.
  An `exclude` may name a workspace member, and a member's optional member no longer ships in what depends on it.
  A version your module writes in its runtime, provided or test table, or in `[java.managed-dependencies]`,
  beats a member's, and a member's version no longer fails a resolve that needs a newer one. A sibling that is
  only a processor is not shipped. Run `jk lock`.
- **What a module declares provided ships in nothing, whatever else brings it**, with what it alone brings:
  Tomcat is out of a Boot war with `starter-tomcat` provided. `jk import` of a Gradle build writes a
  `compileOnly` dependency that the program runs with as a plain one, and `jk export gradle` takes what is
  provided off `runtimeClasspath`. Import a Gradle build with such a dependency again.
- **`jk import` keeps what a BOM that is a module of the Maven build manages**, as
  `[java.managed-dependencies]`; transitive dependencies had other versions. Import such a build again.
- **`jk import` of a Maven build with several compiler executions compiles what they compile together.**
  Their includes and excludes were put in one list, so jsoup's build was green with an empty jar. Import
  such a project again. Levels and arguments that differ between them are named, and any member whose
  `include-src` and `exclude-src` leave out every source it has gets a warning.
- **A BOM's exclusions hold for a package that has exclusions of its own.** Maven applies both, jk applied
  the package's alone, and jars that Maven leaves out were on the class path. `jk lock` drops those jars
  from the lock and names the BOM in `excluded-by`: run it in a project with a BOM.
- **A BOM whose POM leaves its `<packaging>` out versions what imports it.** The AWS SDK for Java 2 has
  one, and its HTTP client, Netty HTTP/2 and event stream jars were missing from the lock and the class
  path with nothing said. Run `jk lock` in a project that uses the SDK.
- **`jk import` carries more of a Maven build, and names what it leaves out:** agents and other `${…}` in
  Surefire's `argLine`, Kotlin's all-open, no-arg and serialization plugins, the Groovy and Scala version.
  TestNG suite files, Kotlin compiler arguments, modules only an inactive profile lists, and a member's
  `target/` paths in test properties are in its report. With JMockit's agent each test class gets a JVM of its own. New:
  `-javaagent:${jar:group:artifact}` in `[java.test] jvm-args`.
- **`[java.build-info]` writes its files.** The table did nothing. The jar now has `git.properties`, and a
  Spring Boot member's `META-INF/build-info.properties` too, with the commit's time in them. Delete `time`
  from the table: it is no longer a key.
- **Annotation processors run in the order the table declares them.** A workspace member's own ran first.
- **A build no longer fails now and then with "Package workspace:… was not found in any repository".** While
  several other Java projects were built, a build that waited 20 seconds for a download could lose what
  the pack had read of its members.
- **A build says when a snapshot library was installed again since the lock.** `jk build`, `jk test` and
  `jk run` went on with the locked jar in silence after another `jk install` or `mvn install`; now they
  warn, naming the library. Run `jk lock` to take the new one.
- **`jk update` with a name that is no dependency fails and names it,** where it said "up to date".
- **`jk new core` makes a member that the root's `members` lists already.**
- **A new library outside git builds with no warning about `git.properties`,** and new Micronaut and Ktor
  projects log from INFO up: `jk run` of the first printed over 1,000 DEBUG lines.
- **`jk run` works in a folder named with accents where no locale is set (Linux).**
- **A build that has to download a jar again sends the login that `[java.repositories]` declares.** Where
  nothing else had changed since the last build and jk's daemon had started anew, it asked without one
  and failed with HTTP 401.
- **An installed service runs again after `jk self update` and `jk self rollback`.** Both stopped it, and it
  stayed down until the next command. It now starts again as the version just put in place, once the
  daemon's jobs are done, under systemd, launchd and Task Scheduler. One you had stopped stays stopped.
- **Windows: the tests of a project in a deep folder run.** With about 225 characters in its path they failed
  with "could not open … java.args". Windows starts no program in a folder of more than 258 characters: jk
  now names the folder and the limit, in place of "The directory name is invalid".
- **A file that cannot be deleted or replaced is named without the system's inner words:** `jk clean`,
  `jk self rollback` and the others said `unlinkat` or `renameat`.
- **The documentation has a small remote cache service to run,** the protocol it speaks, what a machine needs
  before it goes offline, how to ask for an arm64 image, and which variables take effect only with
  `jk daemon restart`.
- **A run that leaves tests to a suite says so.** Plain `jk test` leaves tests tagged `integration` to the
  built-in `integration` suite, and said nothing. It now ends with `suite not run: integration (102 tests):
  jk test -s integration`, in every output, `jk-results.md`, `-O jsonl` (`suitesLeft`) and MCP.
- **`[test.suites.integration] tags = []` gives the built-in suite's tag up**, so tests tagged `integration`
  run with the others. `jk import` writes it where Maven or Gradle runs them, which leaves plain `jk test`
  with the tests `mvn test` and `gradle test` run.
- **An imported Gradle build runs the static nested test classes Gradle runs**: the import writes
  `[java.test] nested-classes = true` in modules with tests. Those of a class under JUnit 4's `Enclosed`
  run once.
- **What `jk import` reads and does not carry is always in its report.** A setting of a Maven plugin that
  has no key in `jk.toml` (`<parallel>`, `<classifier>`, `<webResources>`), and anything in a Gradle build
  that could not be read, was dropped without a word. Each is a row now, and one Gradle task that cannot be
  configured no longer stops the import.
- **`jk import` leaves the Groovy or Scala of the tests out of the module.** A Java library with Spock tests
  shipped Groovy as its own dependency. Import such a project again. Spock and ScalaTest move with the
  language when the import raises it.
- **`jk import` reads Shadow 9's relocations, manifest values that a Gradle provider gives,
  `kotlin("test")` as the variant for the test framework in use, JMH benchmarks as tests, the `war`
  task's name and web application, and `-Xlint:-options`.** For Maven it reads the default folders of the
  protobuf plugin by ascopes, JUnit's configuration parameters, and quoted arguments of `argLine`.
- **`jk import` names a pin that another dependency of the POM needs newer**, with the version to write.
  Maven runs on the older one and `jk lock` refuses it. It names a Lombok too old for JDK 25 as well.
- **`jk import` no longer says that a JUnit version a BOM manages is too old.** It judges the version the
  build resolves, and says nothing where it knows none.
- **`jk import` of a Gradle build carries more, and names the rest.** Excluded tags and TestNG groups become
  suites, the test task's variables `[test] env`, `ignoreFailures` `failures = "report"`, a plain
  `processResources { expand(...) }` `[java.resources] filtered`, `allOpen`, `noArg` and serialization
  `[[java.kotlin-plugins]]`, and the versions of a `java-platform` project go to the modules that take it.
  Included tags, other `Test` tasks, files a `jar { from }` adds and Kotlin's `freeCompilerArgs` are rows
  in the report.
- **A value in `[java.resources.properties]` may name the project's own**: `version = "${project.version}"`.
- **A KSP processor that is a member of the workspace runs** (`[java.processor-dependencies]`,
  `proc.workspace = true`). Kotlin code that used what it generates failed to compile.
- **`[[java.kotlin-plugins]]` is documented** (`docs/user/java/manifest.md`).
- **A library's POM names the versions the library itself uses.** Where an annotation processor locks another
  version of a dependency (Error Prone's protobuf, Dagger's guava), `jk install`, `jk publish` and `jk
  export` wrote the processor's, and Maven and Gradle gave it to whoever used the library. `jk deps`, `jk
  why`, `jk outdated` and `jk update` named it too. All of them now read the project's own class path, and
  still tell of the processor's version, on a line of its own. Install or publish such a library again.
- **The IDE model, the Groovy and Scala compiler's version, `jk audit --vex` and the notes of `jk lock` no longer
  take a processor's version for the project's**, and a lower pin on a processor's library no longer moves
  main's version of it when the lock is written.
- **Cached warnings and reports name the checkout you are in.** A build that took a compile, lint or test result
  from the cache named the files of the checkout that made it, in the terminal and in
  `target/compile-diagnostics.jsonl`. Results kept before still do: delete `~/.jk/cache` to be rid of them.
- **`usages`, `rename` and `delete` read every Go file that the go command compiles.** A package below
  `testdata`, or in a directory starting with `_` or `.`, that a test or a package imports was not read, nor was
  a file that `.gitignore` names: `usages` said "Complete", `rename` said "Nothing is left" and left code that did not compile,
  and `delete` removed what was used. They are read and edited now, by a move of a Go type too. A file
  below `testdata` that nothing imports is named where it writes the name.
- **`jk code signature` undoes the change when a Go test no longer compiles.** With a function that a test passes
  as a value, it kept the edits and said "compiled every package it reaches, tests included". The answer
  now says what was checked. A rename and a delete had the same gap.
- **A call through a Go type defined from an interface (`type Cache a.Store`) is a use of the interface's method**, and so
  is one through a chain or an embedding of such types. `usages` said "Nothing uses it", and `rename` and
  `signature` undid themselves. A field through a type defined from a type its package does not export counts too.
- **`usages` and `rename` of a Go function know the `//go:linkname` lines that name it**, and `rename` refuses what an
  assembly file names, which it left broken.
- **`jk code rename` no longer edits what only has the same name.** With `create(u: NewUser = {})`, a rename of
  `NewUser.name` also changed the unrelated `JSON.stringify({ name: "shop" })` and said nothing was left.
  A TypeScript object literal is now followed through every type the compiler reads it by: defaults, optional
  parameters, unions, generics, arrays, spreads, `satisfies`, returns and JSX attributes. In every language,
  a use matched by name only is edited unasked only where the compiler refuses the change at that very
  place; otherwise it is listed, and `--also` takes it. So template expressions and uses of an environment
  variable are listed too, where failing tests once had them edited.
- **`rename` of a property that a value written in place only sets (`const base: Options = { port: 1 }`) is refused**
  with the one to rename, `Options.port`. `usages` said of it "Nothing uses it".
- **Exact answers on every TypeScript from 3.9 to 7.** On 7.0.2 jk's reading failed on a function that release
  does not have, `usages` fell back to matching names, and `rename` said that the project did not compile.
  When jk's own reading fails, the refusal now says so. A TypeScript installed anew counts at once, with
  no `jk daemon restart`.
- **A use of a workspace package through its `dist/*.d.ts` is a use of its source.** `usages` said "0 sites … Nothing
  uses it", and `rename` and `delete` broke the package that used it. jk follows a declaration map, the
  package's `tsconfig.json` or a bundled declaration file back to the source, and a rename edits both
  packages and checks them after a rebuild. Where the source cannot be told, the answer names the use and
  is not complete, and `delete` refuses.
- **A package whose script is `tsc -b`, or is composite or incremental, builds whole after an edit.** Its `dist` lost
  the files that had not changed, and packages using it failed with "Could not find a declaration file".
- **On Windows, `npm ci` can replace TypeScript 7 while jk runs.** jk kept the compiler in `node_modules` running, and
  Windows deletes no program that runs. jk now ends it when it has been idle for two seconds.
- **A malformed `package.json` is named with its line and column**, not `rpc error -32000 (request-failed)`.
- **`usages` and `impact` say "Nothing uses it" only when the answer is complete**, else "No use found".
- **Lombok, MapStruct and `lombok-mapstruct-binding` build in every module, and again with `--redo`.** The second
  module on one daemon failed with "Unknown property … in result type": jk kept the processors' classes loaded, and
  Lombok notes in a static field that it has run. Annotation processors and javac plugins now start anew for each compile, as in
  Maven and Gradle; only Error Prone's and NullAway's classes stay loaded. A full rebuild with Lombok takes longer for it.
- **Java files in `src/main/groovy`, `src/main/scala` and their test folders are compiled**, as Gradle and Maven do.
  They were left out of the jar and the tests of a green build. A source that nothing compiles (Java in
  `src/main/kotlin`, Kotlin in an `extra-src` folder) is now a warning, `java:not-compiled`.
- **An edit of `lombok.config` rebuilds what it decides.** `jk build` said "Built before, same inputs" and kept the old
  classes. Each `lombok.config` beside or above a source, in the workspace or outside it, and each file it imports,
  is now an input of the compiles that run Lombok, as is a file or directory that a processor's option names by an
  absolute path (the Checker Framework's `-Astubs=`).
- **A Go package whose `TestMain` exits with status 0 before `m.Run` is a warning, not a "Test Failure" beside
  "Tests passed".** The run says "No test ran", or how many packages ran none, on a replay too.
  Which packages have tests is read from their files, by the build's tags, so `--coverage` says it of no other.
- **`[go] tags` and `[go] cgo` choose the files jk takes a Go module to have**, for its keys and its tests, as they do for
  the compiler: an edit of a file behind a tag of `[go] tags` rebuilds.
- **`GOAMD64`, `GOARM64` and their like in the terminal no longer stop `jk test`** ("env GOAMD64 added twice"), and set by
  `go env -w` they rebuild a program linked for another platform.
- **A Node package that only the workspace root's `build` script would build is named,** with the remedy
  (`[node] build = "build"` in the root `jk.toml`), by `jk build` and by `jk test` where its entry waits for that
  build. jk built nothing and said so to agents alone.
- **The root's build that `[node] build` names runs again when a package changes**, or when what it wrote in one is missing or
  edited. After an edit in a package `jk test` replayed it, and the tests passed on the old `dist`. Beside packages that have a
  build of their own it runs every time, but for a plain `tsc -b`.
- **A Node test result counts only for the environment it passed in.** A pass was replayed when a variable the tests
  read had another value. Now any variable that differs runs the test script again, and a build or type-check script too; those
  that only name the terminal, login or agent session do not count
  ([the list](docs/user/workbench.md)). The next `jk build` runs every Node script once, and a shared cache serves a Node
  result only to a machine with the same variables.
- **A Node package's `dist` that no build writes is one of its sources:** an edit there was not seen. So is what a build
  leaves beside an output such as `dist/esm`.
- **After an edit, Vitest and Jest run a package's whole suite when its tests read what its build writes.** Only the tests that import the
  edited file ran, and one that imports `../dist` was carried over as passed.
- **A Node run in which no test ran says "No test ran"**, not "Tests passed": Vitest or Jest with `--passWithNoTests`,
  or `node --test` with a pattern that matches no file.
- **`GOOS` and `GOARCH` in the terminal, or from `go env -w`, choose what `jk build` builds,** as for `go build`, and
  the platform is named. It built for this machine under them. Tests or a program that this machine cannot
  run are refused with the reason, where they failed "outside any test": those of another system, and those of another
  architecture (`GOARCH=arm64` on amd64) unless the machine is known to run them: 386 on amd64, amd64 on an ARM Mac or
  Windows, and on Linux what an emulator such as QEMU is registered for.
- **A Go declaration is named by its package in a module whose path ends in a version.** `jk code usages lib.Foo` found
  nothing in `example.com/lib/v2` or `gopkg.in/lib.v3`, and `rename`, `delete`, `move` and `impact` neither.
- **A project that does not build can be refactored where it does.** An error in one package had every `rename`,
  `delete`, `move` and `signature` refused, or undone as if the edits had caused it. They are now judged by whether they
  add an error, and the answer says that the project did not build before. Where the package edited, or one that
  writes the name, does not type-check, nothing is edited, and the answer names the file. Tests that do not compile and still write
  the name are left to check by hand.
- **An unknown key in `[go]`, `[go.image]` or `[node]` is named with its file, its line and the nearest key.** What a pack
  says of any other key of its table has its place too.
- **Renaming an export renames it in what `vi.mock` and `jest.mock` factories return**, also through a variable, a
  factory passed by name or `vi.hoisted`, in `vi.doMock`, `jest.doMock` and `unstable_mockModule`, and in `__mocks__` files.
  The mock kept the old name, the tests failed, and the answer said "Nothing is left". A mock that jk cannot follow is
  named as left to check.
- **Moving a file that its `package.json` names edits the entry** (`main`, `types`, `exports`, `bin` and the like), also where it
  names what `tsc` writes from the file. The next build failed with TS2307 after "Nothing is left". An entry by a pattern or of
  a bundler, and a path in a `tsconfig.json` or another configuration, are named as not done.
- **A rename, a delete, a move or a signature change by a name that unrelated declarations share edits nothing**, and
  lists each by an address that names it alone. `jk code rename area x` renamed the functions, fields and methods of that name in
  every package, type and file, as "overloads", and `delete` took functions of several packages. Overloads
  of one type, file or package are still changed together. `usages` says how many declarations it answers for.
- **`jk import` writes no password of yours.** Where a Gradle build put a password from the
  `gradle.properties` of your Gradle home or from a variable into a repository's URL, a test's environment or an
  argument, the import wrote it into `jk.toml`, a file you commit. Such a value is left out, and the report names it and the property. A repository URL
  that is no URL for want of a property's value names the property. If an earlier import read such a build, look
  through your `jk.toml`, and change the password if it is there.
- **A login written in a URL is kept nowhere.** The history kept the one in `jk publish --repository`, the template
  folder and git's configuration in it the one in `jk new --template`, an exported build the one of a repository, and some errors
  repeated it. jk leaves it out of every file and message. A template URL with a login is refused, as a git
  dependency's is, and an image registry with one names `docker login`. Delete `~/.jk/store/templates` if you gave
  `jk new` such a URL, and `~/.jk/journal` if you gave `jk publish` one.
- **The history no longer keeps the arguments of `jk run`.** They are your program's, and may be its secrets.
- **`jk-results.md` and `jk history` give the exit code the command ended with**, such as 6 for a failed resolution. They
  said 1.
- **A `@Nested` class that is static runs.** A Kotlin `@Nested class` without `inner` is one. Its tests never ran and the
  run was green. It now runs as under Gradle.
- **A test class that JUnit cannot discover fails the run.** A Kotlin `suspend` test without kotlin-reflect or
  kotlinx-coroutines had its whole class left out, failing tests too, under a green mark. The error names the class and the cause.
- **No test is left out in silence.** Tests in static nested, inner, local or private classes, in abstract classes nobody extends, in
  overrides without `@Test`, in JUnit 4 classes that are not public, and TestNG tests whose data provider is empty are named in a warning, on every JUnit from 5.8.
- **Cucumber with TestNG or JUnit 4.** The scenarios of a TestNG runner class run beside other tests, a failed scenario of the JUnit 4 runner
  has its title and not a base64 string, and no rerun command is printed that matches nothing.
- **An edit no longer deletes what annotation processors generated.** With Lombok on the processor path jk did not see
  what the others wrote, and the next compile took it for leftovers: Micronaut's `$Definition` classes, MapStruct's
  `Impl`s, Dagger's and Immutables' classes were gone from a green build. Dagger's factory of an edited class was lost without
  Lombok too. Such broken results are still in the cache: delete `~/.jk/cache` and the project's `target`.
- **Lombok 1.18.38 and 1.18.40 compile a field with a `{@link}` in its Javadoc.** jk's own reading of the link failed the compile
  with an `AbstractMethodError`. Spring Boot 3.4.5 to 3.5.5 bring that Lombok.
- **A key of several lines in a `.env` file is read whole, and masked whole.** Of a quoted PEM key only the first and
  last lines were masked: the rest stood in the terminal, the history and the reports, and `jk dev` gave the
  program one line of it. jk now reads quotes over several lines, and backticks, as Node's `--env-file` and dotenv do. If
  a build printed such a key, delete its records in `~/.jk` and the project's `target`, and replace the key.
- **A login you correct is used by the next command.** After a refusal the old one was sent for up to a minute, and
  one removed from `settings.xml` for some seconds more. jk now looks whether the file changed before each use.
- **A login in an image's name is kept and shown nowhere.** `jk image --tag bob:password@host/app` printed it, and
  `--registry` left it in the history. Both are refused, as is one in `[image]` `base` or `name`, and the message says
  how to log in.
- **Go subtests named after different secrets stay apart.** Both were called `***`, and the reason of the one that failed
  was lost. The second is now `*** (2)`.
- **`jk publish` refuses a repository URL with a query.** `https://host/base/x?token=…` uploaded to `/base/`.
- **`jk daemon status` says that the daemon is starting** in the seconds after `jk daemon install-service`, not that it is
  not running.

## 0.75.0

**After installing**, in this order:

- **Start with a clean home:** `jk daemon stop`, delete `~/.jk`, then run the installer. Your settings,
  logins, trusted plugins and build history are in it: keep a copy of `~/.jk/config.toml`, then log in
  (`jk auth login`, `jk repo login`) and trust (`jk trust plugin <jar>`) again.
- **In each project:** name `0.75.0` in `[guards] extends` of `jk-guards.toml` if it extends a
  starter guard pack, run `jk lock`, and commit `jk-lock.toml`. Every test suite runs once more.
- **In `jk.toml`:**
  - Move `base`, `name`, `registry`, `tag`, `user`, `ports`, `env`, `labels`, `platforms` and
    `referrers` from `[java.image]` to `[image]`; `docker-executable` is `engine` there.
  - Write `[java.native] graal` as a table: `{ vendor = "graalvm-ce", version = "25" }`. The string,
    and `graal-vendor` and `graal-version`, are refused.
  - `[java.quarkus] version` must be 4 or later.
  - Write a password in a plugin's table as `"env:NAME"`; one written out is refused.
  - Delete `[java.train]`, `[java.grails] boot-version`, `submodules` of a git dependency, and `aot`,
    `aot-runtime`, `aot-package`, `aot-config` and `aot-version` of `[java.micronaut]`. All but
    `boot-version` did nothing.
- **In `jk-guards.toml`:** delete rules of kind `output`, `tiers` or `test`, metrics over a jar's or
  executable's size, coverage or lint reports, and `[guards] coverage-report`; none was ever judged. A
  `cycles` rule with a baseline needs `jk guard freeze <rule> -W "<why>"` once.
- **In scripts:** `jk image --docker-executable` is `--engine`; `jk code move --via` is gone; the
  address `jk web -O jsonl` gives no longer holds the token (`-T` adds it), and a verb's diagnostic
  there is under `diagnostic`.

### The large things

- **`jk image` for every language,** with no Dockerfile, Docker or JVM: a Go program, a Next.js, Nuxt
  or SvelteKit server, and a static site (Vite, Angular) each get a small image that does not run as
  root. It is pushed, loaded into Docker or Podman, or written to a file, and the same sources give
  the same digest on any machine (`docs/user/images.md`).
- **A new dashboard, at the same address** (`jk web`), dark only for now: projects, a run as it
  happens with its failures, a project's files, read-only and highlighted, and the daemon's figures
  and settings. It installs as an app where the browser offers it.
- **Fewer green results that were not true.** Many inputs a build reads were missing from the cache's
  keys; they are there now. The entries are under Builds and cache, and Tests.
- **`jk native` finds or downloads its own GraalVM.** Your code still compiles and tests on the
  project's JDK. Without a table jk takes GraalVM Community; Oracle's is downloaded only where
  `jk.toml` names it.
- **Quarkus 4, and new defaults:** Kotlin 2.5.0, Groovy 6.0.2, Scala 3.10.1, KSP 2.3.16, Gradle 9.9.4
  and Maven 3.10.3, where a project names no version. `jk import` leaves an older Quarkus out of
  `jk.toml` and says so.
- **The `jk` program is a quarter smaller:** 49 MB, from 66, on Linux x64.
- **The first install of a web project is much faster, most of all on Windows.** What jk adds to npm's
  own time for 18,000 files went from 20 s to about 1 s there, and from 1.2 s to 0.2 s on Linux. Where
  Windows Defender scans jk, it adds about 12 s. A long install says whether npm runs or jk saves or
  restores its files.

### Builds and cache

- **`jk lock` and `[java.plugins]`:** a plugin whose jar is not the one pinned fails the lock, with the
  digest to set. It was left out of the lock, and the build then asked for `jk lock`.
- **Windows:** pnpm, Yarn, Bun, Gradle, Maven and a GraalVM are found from PowerShell and cmd, where the
  search path is called `Path`; the first three run as `npm install -g` leaves them there.
- **pnpm, Yarn and Bun:** a changed setting of the manager's own, in the environment or in your settings
  file, installs again. The first build after the update installs once more.
- **Go:** an edit to `go.work`, to the `go.mod` of a sibling or replaced module, to vendored packages,
  to a profile (`default.pgo`) or to a file `GOFLAGS` names builds again.
- **Go programs carry no version control stamp,** since a cached one named an older commit. For the
  stamp, set `GOFLAGS=-buildvcs=true`; jk then links on every build.
- **Node:** an edit to a workspace package, a shared configuration file or a `tsconfig` outside the
  package runs its build and tests again. A run of some tests no longer counts as a pass of the suite.
- **A Maven or Gradle build that reads files outside its root runs every time,** and the notice names
  the path.
- A run you cancelled, or whose files changed while it ran, is not kept as a result.
- A directory that is a symbolic link is followed, so an edit behind it counts. Writing a file again
  with the same bytes runs nothing.
- `jk run`, `jk build` and `jk dev` with `-m` first build the front end the program embeds. A build
  that embeds an unbuilt or outdated front end which is no member warns, with the lines to add.
- `install`, `publish`, `image`, `native`, `docs` and `assemble` fail when there is nothing to make.
  They said "Build successful".
- A result the remote cache lacked is asked for again after five minutes, and a slow transfer goes on
  for as long as bytes move.
- Another jk version's records go after three days without use, a git dependency's sources after 30.
- `jk watch` and `jk dev` no longer lose an edit made as a run ends.

### Java, Kotlin, Groovy and Scala

- **Test fixtures:** `src/fixtures` is found by itself, in Kotlin, Groovy and Scala too. `[java.test]
  fixtures = false` turns it off.
- **`[java.dev-dependencies]`** are beside the program under `jk run` and `jk dev`, and in nothing
  that ships.
- A Java member that uses a Kotlin, Groovy or Scala member gets the runtime that member's classes
  need.
- `[java.test-processor-dependencies]` run on the tests alone, and `inherit = false` there is obeyed.
- Processors see a module's resources, and generators skip build output. `[java.protobuf]
  test-exclude` leaves files out of the test protos.
- Null checks skip generated sources, so their packages need no exclusion.
- `[java.application] lib-versions = false` is applied, and two jars of one file name both ship.
- `jk assemble --minified` leaves its keep rules beside the jar and, with `obfuscate`, the map of
  names.
- Quarkus's `package = "uber-jar"` builds. A Grails application starts with the loader of its own
  Spring Boot.
- A jOOQ step gets the password `jdbc-password` names. It got none.
- A native image is built again when its reachability metadata changes.
- A project below a folder with a non-ASCII name builds in any locale.
- `jk format` refuses a file that is not UTF-8. It used to damage it.
- `jk import` reads more of a Maven or Gradle build as those tools do, and writes no path of your
  machine. `jk skill import` tells an agent how to finish one.
- `jk ide` no longer risks your other SDKs in IntelliJ, and `jk bsp` keeps the diagnostics of runs at
  once apart.

### Tests

- **A suite fails when a test ends its JVM** (`System.exit`), and when test classes hold no test an
  engine finds. Both were green.
- A failed Java test names its file and line. A test JVM that dies says what it died of.
- A test skipped by an assumption says why.
- jk's logins reach a test only when `[test] env` or `[env]` lists them by name. A test JVM's
  `user.home` follows `HOME`.
- Tests run on the nearest installed JDK that fits, also when a dependency needs a newer one.
- `jk test -T` runs JaCoCo 0.8.16, pinned by digest.

### Guards and lint

- `jk guard` judges what this run compiled, and names what it could not judge.
- SpotBugs fails when it could not read a class. A misspelt `fail-on`, `spotbugs-effort` or
  `spotbugs-threshold` is refused.
- `[java.lint] checkstyle-includes` picks the files Checkstyle reads.
- `jk guard freeze <rule> --accept-scope` accepts that a rule now covers less, for every rule.

### Dependencies, logins and publishing

- **Logins stay where they belong:** a redirect to another host gets none, a forge's token goes over
  https only, and your AWS keys go to AWS or your `AWS_ENDPOINT_URL` alone.
- **A login file other users can read is refused,** with the `chmod 600` to run. jk reads no login
  from the system's keychain any more: log in again with `jk repo login`.
- A file whose repository publishes no checksum is not taken from the next repository instead.
- `jk update` moves a version where it is written: a shared version in the root's `jk.toml`, a
  framework's in its table (`jk update grails`). `jk add` refuses a version the workspace shares.
- `jk lock -F` asks every repository again. A lock covers every platform's build tools.
- `jk lock` drops what the lock holds of a module that was removed or renamed.
- POMs mean what Maven takes them to mean: profiles, BOM order and exclusions.
- `s3://` and `gs://` repositories take their own region, endpoint and keys. Mirrors get their logins.
- A repository that limits requests is left alone after a restart of the daemon too.
- Publishing to anything but http or https is refused before the build. A Central upload cut short is
  taken up again.
- `verify-signed = true` and unfetched git submodules are said, not passed over.
- `jk release` works in a Go or Node project, and Ctrl-C twice no longer leaves a release half undone.

### Toolchains and installing

- jk asks no JDK catalogue when an installed JDK fits. Alpine gets a JDK built for musl.
- `jk toolchain install jdk 21` installs 21 even beside a newer one, and `jk toolchain list` shows
  which JDKs have `native-image`.
- JDK downloads go through your JDK mirror, with its login. `JK_PACK_HOST_JDK_URL` counts in the shell
  you run jk in.
- A slow update resumes. `install.sh` gives up on a download that stands still (`JK_INSTALL_STALL`, 30
  seconds), and a failed install puts the old version back.
- `jk tool install` keeps the tool's own environment, and writes over nothing that is not its own.

### Client, daemon and web

- **`jk web` and `jk dev` print an address that signs one page in, once,** instead of one with the
  daemon's token.
- **Each container that shares your home gets a daemon of its own.** Leave `http-port` unset there.
- A `jk.toml` that belongs to another user, above your project, is ignored with a warning.
- Two `jk trust` commands at once no longer undo each other.
- `jk env` hides a secret by its name, wherever it is set. `--export` writes PowerShell on Windows,
  and `-s` names another shell.
- `jk new` no longer takes a `templates/` folder above the project: name its path, or set
  `JK_TEMPLATES`.
- Every line of `-O jsonl` has a published schema (`protocol/schema/client-output.schema.json`).
- A live terminal no longer lists the slowest tests; `-v`, plain output and agents still do. The plain
  marks are `x` for a failure and `!` for a warning.
- `.env` values may have a comment after a closing quote.
- jk's temporary files are in `~/.jk/state/tmp`, removed when the daemon ends.
- The HTTP API serves a project's files, read-only. `POST /api/events/{stream}` and `GET
  /api/toolchains` are gone.

### For agents, and the code graph

- **Every refactoring writes all its files or none.** It refuses a file that changed since, is
  read-only or is a link, and never writes over what you save meanwhile. One cut short is undone by
  the next.
- `jk code signature` names arguments it no longer evaluates, or evaluates twice.
- An answer says when uses may be missing, as for Kotlin's inline functions and constants.
- A Kotlin or Groovy call of an inherited member through a subclass is found.
- A Kotlin use in `sortedBy { it.name }` or `compareBy { … }` is found, and a dynamic Groovy property
  use (`b.code = x`) is found or the answer says it is not complete.
- A type that no code uses, but a string names, is no longer called unused.
- Routes are found through functions that wrap the call. SQL Server's `[dbo].[orders]` and `GO` are
  read.
- TypeScript: a JSX attribute is a use of the prop it sets, so `jk code usages` and `rename` reach it.
- A Go file that does not parse no longer costs its package's neighbours their exact answers.
- MCP: `build` joins a running job only when it has not begun and is the same request; a call after an
  edit is a new one. A relative `dir` is read from the session's project. A failure's text says why.
- Questions no longer hang during a large change, and graphs take less memory.

## 0.74.3

- **Windows: jk opens no console windows.** The background daemon had no console, so Windows opened a
  terminal window for each program it started: `java`, `go`, `node`, jk's own helpers. Nothing jk
  starts opens one now. The daemon installed as a service (`jk daemon install-service`) kept a window
  open from logon on: run `jk daemon install-service` once more to be rid of it.

A project that extends a starter guard pack names this version first:
`cc.jumpkick.guards:<name>:0.74.3` in `[guards] extends` of `jk-guards.toml`, then `jk lock`.

## 0.74.2

This release replaces 0.74.1, which is withdrawn: a jk on it moves to this one. What 0.74.1's section
says of coming from 0.74.0 holds, with 0.74.2 for the version.

A project that extends a starter guard pack names this version first:
`cc.jumpkick.guards:<name>:0.74.2` in `[guards] extends` of `jk-guards.toml`, then `jk lock`.

- **`install.sh` and `install.ps1` have build provenance,** as every other file of a release has:
  `gh attestation verify` proves all of it.
- **A `JAVA_HOME` that is no JDK is said.** jk passes over a home without `javac` for another JDK, as
  before, and now names it and what it lacks: in `jk doctor` and `jk toolchain list`, under a build's
  `-v` and `-O jsonl`, and in the error when no other JDK is found.

## 0.74.1

Run `jk lock` once per project, read what it changed, and commit it: `jk-lock.toml`, `AGENTS.md` and
`.claude/settings.json`, which the first build rewrites otherwise. **The lock is resolved anew, not
converted:** versions of indirect dependencies may move, git dependencies are pinned at what their
reference names now, and a toolchain pinned with `jk toolchain pin` must be pinned again. The files
are of project form 2, which 0.74.0 does not read: update jk wherever the project is built. With
Homebrew or Scoop, `brew upgrade jk` or `scoop update jk` once; `~/.jk` is kept.

A project that extends a starter guard pack names this version first:
`cc.jumpkick.guards:<name>:0.74.1` in `[guards] extends` of `jk-guards.toml`, then `jk lock`. A
build, a test, `jk run`, `jk guard` and `jk lock` refuse a pin at another version, naming the one to
write.

- **jk no longer decides what an agent may do.** That is the agent host's job: its permissions, its
  sandbox. jk runs an agent's call as it runs yours, over the command line, MCP and HTTP. Removed:
  - the refusal of `-C`/`-D`, and of MCP and HTTP paths, outside the workspace;
  - the approvals `publish`, `install`, `uninstall`, `image` and a toolchain uninstall waited on,
    and `jk decide`, which answered them;
  - the refusal of `import` over MCP, the list of verbs `POST /api/jobs` would start, and the list
    of options a pack took over HTTP (`requestKeys` in a pack's descriptor);
  - the `ask` rules `jk agents` wrote into `.claude/settings.json`, which won over your own `allow`
    rules. Those jk wrote are taken out; yours stay.
  - the block on `mvn` and `gradle` (and their wrappers) in a project wired for agents. They run, and
    the agent is reminded beside the result that the project builds with jk; `AGENTS.md` no longer
    says never to run them.
  - `[agent]` `confine`, `roots`, `confirm-outward`, `http-verbs` and `import` in `config.toml`.
    Delete them; `check-limit` stays.

  Whoever holds the HTTP token can now start any verb in any directory you can reach
  (`SECURITY.md`).
- **`jk-lock.toml` holds the Java rows as TOML tables:** one `[[pack.java.artifact]]` per artifact,
  naming the members that use it and in which scopes, where each member had a text of its own in the
  old lock's format. A workspace of 46 members went from 23,778 lines to about 6,500. A lock an
  earlier jk wrote is not read: run `jk lock` once per project, and read the diff before you commit
  it, as every version is chosen anew. The verb that writes the new lock warns of it.
- **A Java lock that a merge or an edit changed is refused.** Git can merge two branches' locks
  without a conflict and give a member a version it never resolved. Each member's table now holds a
  digest over its rows: when they do not fit, or a row does not parse, every verb fails naming it and
  `jk lock`, which warns and writes it again, keeping the versions of every row that reads. Before, a
  build resolved everything anew in its place. `jk add`, `jk remove` and `jk update` refuse a lock
  that is broken or does not parse before they change `jk.toml`; so do `jk release`'s relock, `jk lock
  -m` and `jk lock --update-lock` one that does not parse.
- **`jk lock` normally needs the network**, as it resolves; a build over a lock that is up to
  date fetches only what this machine lacks.
- **`jk lock`, `jk update` and `jk agents` work with updates off** (`JK_AUTO_UPDATE=0`,
  `auto-update = false`) in a project of an older form: the first two bring the lock and the agent
  wiring to the installed jk's form, `jk agents` the wiring alone. On a CI the release that reads the
  project's form runs them.
- **Java: a jar that could not be asked for is never taken for one that does not exist.** Offline, with
  a compiler's or a plugin's jar missing from this machine, `jk lock` pinned the closure without it;
  it fails now, naming the jar. So it does where no repository serves the plugin SDK a plugin needs.
  A compiler it cannot resolve at all it leaves unpinned, and warns. A lock written again offline keeps
  the rows of other platforms; it fails when this machine's own jar is not here.
- **Java: the lock says which platforms it was made for,** and which artifacts no repository publishes
  for which of them. A build on a platform without its jar is refused by any lock, whichever machine
  wrote it, naming the jar, what needs it and the `exclude` that leaves it out on every platform;
  before, some built without the jar and said nothing. The build that makes such a lock is refused
  too, and writes it. `jk tree`, `jk why`, `jk outdated`, `jk export` and `jk ide` answer, with a warning. Each online `jk lock` asks
  again for what the lock says nobody publishes, so a jar published since is taken. `jk lock` warns when the jar is this machine's
  own, or when one the lock held is published no more; `-v` and `-O jsonl` tell of the others. A
  platform added to `[java.resolve] lock-platforms` offline fails like a new dependency.
- **Java: `jk update` works over a lock whose builds are refused** for want of this machine's jar, so
  that it can move the project to a version that has it.
- **Java: a plugin's warning while the lock asks it for its dependencies is shown** (Quarkus); it was
  dropped.
- **Java: offline, `jk lock` no longer drops other platforms' tools** (`protoc`, `aapt2`) from the lock.
  At another version of the tool it fails, naming the file it could not ask for; at the same version
  it keeps the rows, and warns of a platform the lock before it had none for.
- **A lock jk cannot read is never passed over in silence.** `jk deps`, `jk why`, `jk outdated`,
  `jk export` and `jk sync` warn that they resolved without it and name `jk lock`, and `jk toolchain
  list` that its pins do not bind. `jk lock` that cannot write the lock fails, naming the file in the
  way (a `.mcp.json` with a comment, say), where it said the lock was up to date.
- **Java: a message about `jk.toml` points at the file.** Its line, column and key are the ones you
  wrote (`[java.test.suites.db]`, `java.dependencies.lib.version`); several pointed at the wrong line
  and named keys without `java.`. More misplaced or misspelled keys are named with the table or the
  spelling that was meant, and an unknown key of `[profiles.<name>.java]` is refused instead of
  ignored.
- **Java: a workspace root that lists itself as a member (`members = [".", …]`) builds,** and
  `jk add` and `jk remove` work in it.
- **Java: published POMs list dependencies in the order `jk.toml` does.** One written as a table
  (`lib = { workspace = true, … }`) came after every plain one.
- **Java plugins: messages name the table as users write it, `[java.<table>]`,** in the SDK's
  `PluginConfig` and in jk's own plugins. jk no longer rewrites `[<table>]` in a plugin's messages:
  a plugin that writes its own messages names `[java.<table>]` itself. `table` in `jk-plugin.toml`
  stays the bare name.
- **Java: `[java.install] product-lib` and `product-bin` are gone**, and with them
  `JkBuild.Install` of the plugin SDK's model: only the Java-only jk installed itself with them.
- **Java guards: a `depend` rule's findings are keyed `<member> [java.dependencies] <coordinate>`,**
  so frozen ones come back once: run `jk guard freeze` again.
- **Java: `jk guard` and `jk format --check` failed on files the formatter skipped** ("not
  formatted: skipped"), on the first run after the cache was cleared. A skipped file is clean.
- **Java: a cancelled build could break every later one** with `release version 25 not supported`
  or `ClosedChannelException`, on the right JDK, until jk's daemon was restarted. A cancel that came
  as a compile started interrupted it, which javac does not survive.
- **Java: `jk guard` could time out formatting a large workspace** ("not formatted: timed out after
  3.1s") when many members were formatted at once: they now share the machine's processors.
- **Java: a build, `jk lock` or `jk format` could stop for good on a cold start,** most likely on a
  machine of few cores: the Java harness's threads all waited for a class one of them was loading,
  and that one for a lock the JDK had handed to a thread left without a processor. The harness no
  longer uses the JDK's virtual threads.
- **Java: `[format] exclude` was ignored** in every project whose `jk.toml` has a `[java]` table.
- **Go: a correct rename could be refused** ("the build passed, but the compiler's references are
  not the planned ones") and undone, and a question could miss uses in an answer it called complete.
  The code graph dropped the type-checked facts of files written after it had listed what changed
  and before it had read their package.
- **Go: an edit undone within a second or two could leave a file without type-checked references**
  until its next edit, while jk called its answers exact. It had to land while jk was reading the
  file: the facts of the edited text were kept as those of the text put back. The pass now runs again.
- **Go and Node: a failed test is located in a file that exists.** `go test` prints a file's base name
  alone, and jk put it in the module's directory (`server/api_test.go` for
  `server/internal/api/api_test.go`); a panic was located in the standard library. A Node failure had
  no location, and an agent read `file:///` URLs out of its stack.
  jk runs `go test` with `-fullpath` to know the file, so the first `jk test` runs again what Go's
  own test cache held. A test's output names files by path, in the checkout it is read in.
- **A Go package that does not compile is no longer counted as a failed test.** The headline could say
  "10 of 9 failed"; it now counts tests alone and adds "2 test containers did not run", as do
  `jk-results.md`, `jk history` and, as `failedContainers`, the records.
- **Homebrew and Scoop install a small script in place of a second jk.** The package was a whole
  copy of jk (60 MB) that only started the one in `~/.jk`; it is now 19 KB. With Homebrew the first
  `jk`, whatever the command (plain `jk` printed help and installed nothing), installs jk into
  `~/.jk` with the same installer as `install.sh` and runs it, on CI too. With Scoop, `scoop install`
  does. jk updates itself there as before.
- **Two `install.sh` runs at once on one home no longer spoil each other's files.**
- **jk without a home directory stops instead of guessing one.** With neither `HOME` (`USERPROFILE`
  on Windows) nor `JK_HOME` set it kept its files in a `.jk` of the working directory, while the
  Java harness wrote the `~/.jk` of your account. It now says what to set; `jk --version` and
  `--help` still answer. With `JK_HOME` alone, everything stays under it: the user's home of that
  run, for jk and all it starts, is `$JK_HOME/user`.
- **Gradle and Maven keep to your `HOME`.** Under a `HOME` that is not your account's, as a sandbox
  or a test has, their JVM still took the account's: `mavenLocal()` in a build jk ran through Gradle
  (`jk gradle`, `jk import`, a Gradle project built with Gradle), and all of Maven's `~/.m2` in a
  project built with Maven.
- **Java: `jk guard` says when guard tests were not run.** It passed a module whose rules are
  `@Guard` tests under `src/guard` without a word, though jk runs none of them. `jk guard` and
  `jk test -g` now warn, naming the modules; `jk guard explain --schema guard-test` says so too.
- **Java: a source or test directory jk cannot read fails the build.** Where its Kotlin, Groovy or
  Scala sources, or its tests, could not be listed, the build could pass with them left out. The
  error names the directory. One that does not exist is still fine. In the simple layout a directory
  beside `src` that nothing names as a suite and jk cannot read is left out; `jk test -A`, which
  would have run a suite there, warns of it.
- **Java: a test suite added to a simple-layout project is run.** `jk test -A` or `-g` that had just
  passed went on passing without a new `integration/src`, and `jk test -s perf` went on calling the
  suite unknown after it was made, until something else in the project changed.
- **Java: the first test in an `[java.test]` `extra-src` directory is run,** whether the directory was
  empty or did not exist yet. `jk test` that had just passed went on passing without compiling it, in
  a module with no other tests; `jk test -S` went on leaving out a module whose new test matched, and
  a first file in `fixtures` was missed too.
- **Java: a simple-layout member that is a link builds where no locale is set.** A directory beside its
  `src` with a name outside ASCII, `données`, failed every build there.
- **Java: `jk test -A` at a simple-layout workspace root no longer compiles its members as test
  suites of the root.**
- **Java: a JVM that dies without a word is no longer blamed on `JAVA_TOOL_OPTIONS`.** The line a JVM
  prints about that variable, `_JAVA_OPTIONS` or `JDK_JAVA_OPTIONS` stood as the reason a test JVM,
  a build script or a Gradle import failed; it is left out.
- **Java: a build that just passed sees what a manifest or a plugin names once it is there.** Until
  something else changed, jk went on without the first Kotlin, Groovy or Scala source in a directory
  a build plugin adds, the war's `webapp` made after the first build, the sources of a new
  `extra-src` directory in the sources jar, and what a build script read there. A plugin's tool that
  jk's store had lost failed the build until then too, as did a third-party plugin's own jars.
- **Java: files with names outside ASCII are packaged in any locale, under their own names.** With
  no locale set, a resource such as `données.json`, or one in a Node member's output, failed the
  build, as did a resource or source-template directory with such a name; in a Latin-1 locale they
  could be packaged under a garbled name or left out.
- **Java: `jk ide --print-model` names the class directories the build writes,**
  `target/<member>/classes` and `test-classes` under the workspace root. It named
  `<member>/target/classes`, which no build fills. Build servers (`jk bsp`) and the VS Code extension
  read the same.
- **A credential the test environment takes from the shell is masked in output.** With
  `[test] env = [{ API_TOKEN = "${CI_VALUE}" }]`, a test that printed the token had it shown and
  recorded, unless `CI_VALUE` was in a `.env` or named in `[env]`. Names with `AUTH`, `PWD`,
  `PASS`, `PAT` or `DSN` as a word (`BASIC_AUTH`, `DB_PASS`, `GITHUB_PAT`) count as credentials too.
- **`go list` and `git` no longer get jk's own secrets** (the remote cache's token and key seed,
  `JK_REPO_*`), as other processes a build starts do not.
- **No cache record holds a value a setting takes from the environment.** Records held it as text, and a
  build that uploads sent it to the remote cache (`DATABASE_URL = "postgres://u:${CI_X}@db"`). A
  result keyed on a variable's value, or on your own `.npmrc`, Maven or Gradle settings, is now shared
  only under the team's key seed, and a credential's never. Older records keep what they hold: purge the remote cache, change the
  credentials that went into such settings, and delete `~/.jk/cache` and `~/.jk/journal`.
- **Java: resolving no longer leaves files in the store.** Each version list read from a repository
  left a `.put-*.tmp` file in `~/.jk/store/repos` for good. Downloads now also delete those older
  than six hours, as a killed jk leaves.
- **`jk release` that could not ask git something while taking a release back says so,** and
  `jk release --undo` finishes it. It took a failed git command for "not there" and could leave the
  version commit's files staged, or the tag behind with nothing left to undo. A release whose
  remotes git could not list is refused before anything is cut, where it was cut and not pushed; and
  a version commit that git has pruned no longer stops the next release.
- **`jk release` reads git the same whatever your git settings are.** With `log.showSignature` on and
  signed commits it refused its own version commit; the tag named in a refused publish came in
  columns with `column.ui`.
- **The daemon lets go of a code graph's files once nothing uses them.** A replaced graph's file could
  stay mapped, its disk space held, for as long as any small value beside it in memory lived.
- **A stray `package.json` or `go.mod` in your home directory is no project of the folders below it.**
  `jk agents` in a folder of no project wrote `AGENTS.md`, `CLAUDE.md` and the agents' settings into
  the home. A `jk.toml` there still makes the home a project of what is below, and a native workspace
  file (`go.work`) one of the members it lists. The error of a folder in no project says when the
  search ended at the home.
- **`jk add`, `jk remove` and `jk update` lock the member they edit and those that use it,** from any
  directory. Run inside another member, `-m` left the change out of the lock; the members that use
  the edited one kept their old rows; and a CI called the lock out of date after any edit made in
  one member of several.
- **`jk update` of one member (`-m`, or run inside it) moves that member and those it uses, no other,**
  a project another member builds from source included. Java: it warns when a member left as it is
  runs a library older than one it uses now compiles against, naming both versions and the
  `jk update -m` that moves it too, or the selector, managed version or BOM that holds it.
- **`jk selective`, the affected tests and the lock after an edit never leave a member out in
  silence.** Where two members used each other through their tests, or one built a git project, only
  `[uses]` counted and the members that use a changed one were not selected. A member whose
  `jk.toml` could not be read is now selected with those that use it, and a warning names it, as it
  does a project built from source that could not be included.
- **`jk release` outside a git repository looks at the lock first.** Over a `jk-lock.toml` that does
  not parse it installed and published the release, and only then refused. It now refuses before
  anything is installed, published or moved.
- **`jk outdated` and `jk update` name a repository they could not ask.** They passed over it, and
  said that every dependency was at its newest version. When a package's versions could not be
  listed at all it is an error, and `jk update` changes nothing; when another repository, or a copy
  of the list from an earlier day, answered instead, or the repository is `optional`, it is a
  warning.
- **Security. Java: the repositories of the workspace's root count for every member and every
  fetch.** A repository declared only at the root, and the `groups` it claims, reached a member's
  dependencies and nothing else. Rule packs, compilers, plugins and their tools, KSP, JaCoCo, R8,
  the native image's metadata, the formatter, IDE sources and a template's versions were asked of the
  public repositories, which saw the private names and whose bytes a first lock pinned; `jk publish`
  did not find the root's repository, nor did `jk outdated`, `jk update`, `jk why` and `jk add`. All of
  them now ask the same repositories. If a claimed rule pack or tool was locked before, run
  `jk update` and check the `jk-lock.toml` it writes.
- **A claimed group stays with the strongest claim.** The root's and your configuration's `groups`
  outrank a member's, which could claim the root's group for a repository of its own. A pinned file is
  no longer asked of the repository its row names when another one claims its group, and Quarkus's
  own resolver keeps to the claims too. `groups = ["*"]` now takes what JumpKick publishes as well, so
  that repository must carry it.
- **Security. Java: a claim cannot be lost by reusing a repository's name.** A project or a member that
  declared a repository your `~/.jk/config.toml` has too replaced it, with its `groups` and
  `blocked`. One name at one URL is now one repository, with every declaration's `groups`; one name at
  two URLs is an error. `releases = false`, `snapshots = false` and an explicit `false` of
  `allow-insecure`, `allow-unverified` or `optional` hold whichever declaration says them, and a
  member's grant of those three counts only when a root that declares the repository grants it too. A
  project cannot give `central`, `google` or `jumpkick` another URL when your configuration claims
  groups for it at its own. Your table for a name that claims and blocks nothing gives way to a
  project's URL on the same server, and your login serves every path of it.
- **Security. Java: a password in a repository's URL is no longer in the errors** about that URL.
- **Security. Java: a claim holds over what the store kept.** Quarkus's build-time files, a compiler
  the lock does not pin and the native image's metadata were taken from an earlier download whoever
  had served it; `jk update` pinned those Quarkus files again. A rule pack pinned from another
  repository than its claimant is a warning; `jk update` pins the claimant's.
- **Java: a claim that cannot work is an error.** `groups` takes `com.corp`, `com.corp.*` and `*`;
  another pattern is refused with what to write. So is a repository table of `~/.jk/config.toml` that
  cannot be read, which was skipped, its claim with it.
- **Java: `jk publish` takes a repository from the member's own table or the workspace root's**, not
  another member's.
- **Java: `jk-lock.toml` pins KSP** by digest, as it does the other compilers. Until `jk lock` is run,
  a build of a member with Kotlin and processors warns that it is not pinned.
- **Java: a resolve or a plan that goes silent says where it is stuck.** After 75 seconds with nothing
  sent to jkd or heard from it, the pack host writes its threads to jkd's log, once; if it waits for
  jkd itself, it writes how many of its requests are unanswered.
- **`jk update -m` leaves the rule packs alone when no member of theirs moves**, and a project built
  from source beside this one no longer drops this one's rule pack pins.

## 0.74.0

**Upgrading from 0.73.1.** Run the installer again (`curl -fsSL https://jumpkick.build/install.sh |
sh`, or `irm https://jumpkick.build/install.ps1 | iex`), once: a version `jk self update` of 0.73.1
installs has no signed record, so the background update cannot roll back to it. Or delete `~/.jk`
first and start clean. From then on jk updates itself. Then commit the `jk-lock.toml` and agent
files the first build in each project rewrites, and delete `~/.jk/agent-hook` if it is there. The
action cache starts cold once. A CI that uploaded to a remote cache on `CI` alone, and any Jenkins,
TeamCity or CircleCI job, sets `JK_CACHE_REMOTE_WRITE=1`.


- **`jk test` says "passed before, same inputs" only when no test ran.** Where some tests ran and
  others passed before, it counts both (`Tests passed: 1 ran, 10 before, same inputs`), and a
  kept step that runs no tests (a plugin's test model, a coverage report) no longer decides it.
- **A CI's build never writes `jk-lock.toml`.** With the lock missing or out of date (a pin of
  `jk.toml` moved), a job on a CI goes on with what it resolved, leaves the file as it is and
  warns: run `jk lock` and commit it. `jk lock`, `jk update` and `--update-lock` write there as
  everywhere; updates turned off alone (`JK_AUTO_UPDATE=0`) keep no lock from being written.
  Two things refuse instead, before they run a step. On a CI, an upload that is no release (a
  snapshot image) needs a current lock or `--update-lock`. And a release from a git checkout is made
  only from the lock its commit holds, on a CI or not, `--update-lock` or not: missing, out of date
  or not in git (a `.gitignore` that names it), it is an error of `jk publish` (`--dry-run` too), of
  `jk release` before it tags, and of a build, package, image, install or docs verb at the clean
  release tag, which says what to do: commit the lock and move the tag there. A lock behind a git
  filter (git-lfs, git-crypt) or a link inside the checkout counts as the file it stands for; a
  filter that is missing or fails is refused with git's reason. `jk test`, `jk guard`, `jk run` and
  the like still run there, as a snapshot, and warn with the version they ran as.
- **A job at the release tag leaves the tree clean, and so does `jk release`.** No job there moves the
  project's form, refreshes jk's section of `AGENTS.md`, writes a moved lock, formats before
  `jk guard` (it checks) or quarantines a flaky test: any of these made the publish after it a
  refused snapshot. `jk release` commits everything its relock rewrites, `AGENTS.md` and the agent
  files included, and where moving the version, the relock or the commit fails, or you press Ctrl-C
  before the commit is made, it takes the tag and the changes back, so you can fix the cause and run
  it again. An untracked file counts as a change to the tree even where `status.showUntrackedFiles`
  is `no`.
- **`jk release` never discards or commits a byte it did not write.** It looks at the tree again after
  the build, right before it tags, and stops at any change made meanwhile. Its commit holds its own
  files alone: what else you staged or edited stays as it was. Taking a release back puts back only
  the files that still hold what jk wrote and the tag it made, and names what it left. A release that
  a kill or a power loss cut off is taken back by `jk release --undo`, which touches only a release
  jk cut in that checkout: not a tag you made, nor a version commit you amended, nor a release that
  was pushed or whose upload began. While a release runs, a second one or an undo in its checkout
  says so and stops.
- **`jk release` works in a checkout inside another project's**: a worktree nested in its main
  checkout, a workspace member that is a git repository of its own.
- **A git filter that hangs stops a build after 30 seconds**, with an error naming the git command,
  where one that kept git's output open could hold the job for as long as it ran.
- **No login lookup carries the signing passphrase or the remote-cache token.** `jk import`, and a
  build that looked for a toolchain, could hand a pack's host `JK_GPG_PASSPHRASE` and
  `JK_CACHE_REMOTE_TOKEN` from your shell when it looked up a repository's login.
- **A lock is as current in a CRLF checkout as in an LF one.** With Git for Windows' `autocrlf` a
  current committed lock read as out of date wherever the project has a `jk-guards.toml`, and the
  lock `jk lock` wrote there was out of date everywhere else. Line ends no longer count.
- **`jk agents` at a group root says how to work there.** Where `jk.toml` only lists `[workspaces]`,
  the `AGENTS.md` section named verbs that answer only in a project; it now says to work inside one
  member, which verbs run over every member and which run only in one. Run `jk agents` there again.
- **A rename says what still spells the old name.** A symbol's rename ends with every place a
  file the graph reads still writes the old name, either case: another declaration, an anchor
  of that name (a SQL column), or text not proven a use of it, eight entries named and the rest
  counted.
- **`CI=true` alone no longer uploads to a remote cache.** A coding agent's verification build
  sets it on a laptop; it stays strict and plain, and now uploads nothing, saying why to agents. Whether a build uploads is decided per build from the
  asking `jk` command's environment alone; a build jkd starts by itself never uploads. By default
  a build uploads only on a CI jk knows by its runner's own variable and its pull-request signal
  (GitHub Actions, GitLab CI, Buildkite, Travis CI, Bitbucket Pipelines, Drone, AppVeyor, Azure
  Pipelines, AWS CodeBuild), and never for a pull or merge request of any of them or of CircleCI,
  whatever the settings. A CI that relied on `CI` alone to upload, Jenkins, TeamCity or CircleCI
  (a pull request of its GitHub App or GitLab integration sets no variable) sets
  `JK_CACHE_REMOTE_WRITE=1` in the jobs that should upload.
- **One limit holds everything jk can rebuild in its home.** The store, action records, the go
  command's entries, laid-down packages, planning files, graphs and the toolchains jk installed
  all count against it, a blob once; over it they go in that order, least recently used first,
  toolchains last, never one a running jk holds or one used within the day. The limit is 2% of the disk holding the home,
  within 4 and 16 GiB, on a CI too; `JK_MAX_CACHE_SIZE_GB`, or else `[cache] max-size-gb` in
  `<home>/config.toml`, sets another (`JK_MAX_CACHE_SIZE_GB=4` for a flat 4 GiB). A pass also
  runs once the cache grows by a quarter of the limit, and when the disk runs low (under max(2
  GiB, min(10 GiB, 5%)) free) jk warns once per episode (`core:disk-low`) and keeps its cache
  under half the limit; a toolchain download that does not fit on the disk is refused. `jk cache usage`, its `-O jsonl` record
  and the MCP `disk` tool say each part, the limit and where it came from, the disk's free space
  and the last pass. A toolchain jk installed that nothing used for 60 days is removed and fetched again
  when next needed; an offline build then fails, saying it needs a download. `jk toolchain
  uninstall` refuses an install another running jk is using.
- **A rename at a shorthand writes the property and the value apart.** Renaming a const read as
  `{ origin }` gives `{ origin: source }`, and renaming a property gives `{ start: origin }` in an
  object literal and in a destructuring pattern, so the other name keeps its own, an object
  literal's own shorthand property included; the TypeScript host reports both names of each form
  exactly. A name whose parse cannot say is never rewritten:
  the rename refuses, or lists it under `Left as they are`.
- **Refactoring answers spare the turns agents spent checking them.** `check=true` runs the
  packs' default check steps after the proof's build (`passed, vet included`), naming the findings
  in the files the change edited apart from those in files it did not edit; they never fail the proof. `signature` refuses a body reading the new name outside a
  declaration of its own in scope, saying what binds it and where, or that jk cannot tell; without
  `propagate` it says what the calls now pass and that `propagate=true` threads it instead,
  quotes a new parameter as the declaration reads (`final`), and answers a kept parameter retyped
  with an argument with the call that retypes it. A file move says what its edited lines read
  and what stayed behind; a rename names a site edited by name once, as it now reads, and the
  namesakes it left outside the field's type. `usages`, `find`, `read` and `query` take `goal`.
- **A busy machine's first code-graph answer no longer waits for the graph's cache files.** The
  parse helper hands its facts over in one spool file and stores them in the cache after the
  answer: beside 24 busy loops the first index of this repository took 6.5 s where it took 7.9 s
  (8.7 s where it took 9.4 s with the previous run's files being deleted beside it), idle
  unchanged at 2.05 s. The helper's own peak memory rose from about 205 MiB to 270-313 MiB, as
  every core now parses at once; jkd's is unchanged.
- **A file jk's agent wiring no longer writes is taken out.** The begin marker of jk's `AGENTS.md`
  section lists the files the wiring holds (`files=…`, a file of jk's alone with a digest of what
  jk wrote). A job that brings the wiring to a newer form, and `jk agents`, delete a listed file
  of jk's it no longer writes while it is unedited, take jk's entry out of a listed shared file,
  and name each in the notice; an edited file stays, named.
- **`signature` threads the callers nothing in the workspace calls by default.** With `propagate`
  they take the new parameter, named up front in the answer as what code outside must now pass;
  `uncalled=false` keeps them, and a change reaching them is no longer refused to ask.
- **On Windows, paths through a directory junction resolve everywhere.** With jk's `cache`
  directory a junction to another drive, a git dependency with a `path` failed as "no such
  directory"; a `CLAUDE.md` linked through a junction was left unwired; and a Maven or Gradle on
  `PATH` or a ceiling directory behind one was not known by its real path.
- **Pack files come from the release site the home names.** `jk pack install java` and a Java
  project's first build ask `[release] site` in `<home>/config.toml`, as updates do, where they
  asked jumpkick.build whatever it said; `JK_RELEASES_URL` goes over it for the command it
  is set for (a build, `jk new`, `jk sync`, `jk ide`, `jk bsp`, `jk deps`, `jk outdated`, `jk add`,
  `jk export` and the rest), no longer for every project from the shell that started the daemon. A refused pack
  archive names the URL it came from.
- **A release site jk cannot read, or that carries a login, stops the fetch.** With a `config.toml`
  that could not be read, jk's updates asked jumpkick.build in place of the site it names; now they
  say what is wrong and ask nothing. A login in the URL of `[release] site` or `JK_RELEASES_URL` is
  refused, and never printed.
- **A Homebrew or Scoop jk installs jk into `~/.jk` and runs it there.** Its first command installs
  the latest release the way the installers do (site and keys from the binary and `~/.jk/config.toml`
  only, never older than itself), and that jk updates itself; `brew upgrade` and `scoop update`
  change only the entry point. It runs as itself on CI, with the off switch, offline and for
  `--version`, and refuses a home others could change. A Homebrew or Scoop install upgrades to
  0.74.0 and its next command installs into `~/.jk`.
- **`signature` and `rename` refuse a Go method a library may call through its interface.** The
  Go facts relate a method to every interface with an exported name in the packages the workspace
  depends on (built for this platform, outside `internal` and `vendor` trees), not only those its
  package imports, so `T.MarshalJSON` (`encoding/json.Marshaler`), `String` (`fmt.Stringer`) and
  the like are refused before any edit, where the change used to compile and the library stopped
  calling the method. Both refusals name what is outside the workspace readably, shortest first,
  and offer the `usages` to change it by hand. A Go module replaced by a local directory is named
  by its source (version `.`), as its own extraction names it.
- **`signature` never passes a value chosen by its type.** A new parameter's argument is passed
  where the call sees it by name; a call that does not gets the pack's placeholder (listed with
  its function, as before) or refuses the change, never another value of the same type it
  happens to see. The answer names every generated file edited (past eight, the rest in its
  record), and `signature`, `move` and `pull up` keep CRLF line endings in a CRLF file.
- **The agent wiring is never written through a symlink put in place meanwhile.** Each write
  resolves its path again right before the rename, and a job's regeneration stops at a file that
  leads out of the project now.
- **Regeneration lock files are swept.** A `jk-wiring-*.lock` in the temporary directory older
  than a day that no process holds is removed, at most once an hour a process.
- **A JSON agent file that begins with a byte-order mark is edited, and keeps it**, where it used
  to stop the regeneration as not strict JSON.
- **One truthiness for "this is CI".** Every CI variable counts when set to anything
  but empty, `0`, `false`, `no` or `off` (`CI=no` and `CI=off` no longer count). What jk refrains
  from on a CI (updates, implicit writes, rewriting formatting ahead of `jk guard`) reads `CI` or a
  well-known CI's own variable (`GITHUB_ACTIONS`, `JENKINS_URL`, `TF_BUILD`, …), so Jenkins, Azure
  Pipelines and TeamCity count without `CI`; what a person sees (output modes, glyphs) reads `CI`
  alone, so a variable a developer exports for another tool never changes it.
- **`jk watch` is not left excusing a write that never happened.** jk notes its own write of the
  lock or the agent wiring only right before it lands, and takes the note back when it fails.
- **`signature` with `uncalled=false` says what it kept.** The functions kept because nothing in
  the workspace calls them are named on their own line (they call the change directly, still take
  their old parameters and pass the stated value) and counted in `Left:`, never "Nothing is left".
  A function kept for another reason (it declares or reads the name, a framework calls it, …) is
  named with that reason.
- **Wide refactoring answers are short.** Past a screenful, `rename`, `move` and `signature`
  count the edited files and lines by directory, name a few threaded functions, and end with the
  file holding every file's lines and every name (one per answer, its first line the call; the
  newest 20 kept); where none can be written, the answer keeps them. In an agent's session
  `new_sha` names only the files whose sha it was given; the command line still gets every one.
- **Answers say what they did not do.** A proof's build names the check steps the project's check
  plans that it did not run (Go: `check steps not run: vet`, never where `[go] vet = false`; packs
  declare these with `checkDefault`, and the key that turns one off with `checkKey`); a file
  move's mentions of the old path say they are text (documents, comments, strings) no import
  resolves.
- **Leaner static context.** `skill(tool=X)` for a tool on the client's own list answers one line;
  the AGENTS.md section names `signature` where it is served; tool cards trimmed; the section's
  line on rewriting is an HTML comment, which Claude Code leaves out of the agent's context. The
  next build rewrites a wired project's section.
- **A Java test JVM that passed is never cut as hung.** Its silence window ends with its last
  result; a JVM that then does not exit is ended after a minute, green, with a warning saying so.
- **`signature`'s `propagate` threads a parameter through the callers in one call.** The callers
  with none to pass take it and pass it on, `true` the direct callers, a number that many levels
  (`jk code signature … --propagate=N`; `--propagate` alone is one, `--propagate 2` is refused
  with that form), when what they would pass is the first alternative stated and a literal (a
  number, a string with no substitution, a boolean, null; Go's `true`, `false`, `nil` only where no
  file the callers' calls are in, nor its package, declares that name) or the placeholder: `reason: string <-
  "auto"` gives every direct caller `reason` and their callers pass `"auto"`. Anything else (a
  name, `this.x`, a call, `new`, a composite, a template with `${…}`) or a later alternative is
  passed as written and its function keeps its parameters. A function given it passes it only to
  the functions the change edits, and in place of the placeholder only where that is a changed
  function's argument. Kept too, each named with why while the rest of the level is threaded:
  ones that already use the name (read from the syntax tree, a Go receiver included), overrides
  of a library's interface, every Go method (it may satisfy an interface checked only at run
  time), variadic functions, ones reading `arguments`, ones whose file does not see the new type,
  JavaScript files' functions (their calls are not all known), and one that cannot be changed. A
  target whose body reads the new name undeclared (a field, an import, a global) is refused before
  any edit. The functions nothing in the workspace calls are threaded too, named as ones code
  outside must now pass it to; `uncalled=false` (`--uncalled=false`) keeps them. After a hand
  edit of the declaration the calls lacking the parameter are given it; a call passing anything is left as it is, so the same call again edits
  nothing; another type or place for the name is refused. An answer that kept any ends `Left:`,
  per kind, with what they still pass, why, and what would change it; a refusal says what would be
  kept; callers past the levels asked are named, with no call to thread them. A stated value that
  is not one expression is never written into calls: `[...]`, `/* same */` keep an old parameter's
  arguments, anything else is refused, its `Try:` the form. At most 1,000 functions a call; past
  it the `Try:` is a call that does fewer. The answer names every function and file. A string, 0
  or a negative for `propagate` is refused. Its card and the `code` skill page say to call it
  before editing the function, then use the parameter.
- **A `signature` refusal's `Try:` applies as written**, in Go, Java and TypeScript, carrying
  `propagate` and `uncalled=false` as asked: a new parameter named alone is declared with its
  argument's type (`1L` a `long`), one given no argument is offered its type's zero (`""`, `0`, `false`,
  `nil`, `Optional.empty()`), never dropped nor renamed; an argument some calls do not see is kept
  first, the zero after (`why else ""`), threading asked or not. A type with no honest zero (a function
  type, a rest parameter, a boxed number) and a value only the asker can say (one that does not
  read, `x <- ...` for a new `x`) get `<expression>`, which is refused if sent as is. `x <- ...`
  keeps what the calls passed for an old `x`. Its card says position 1 is the first.
- **The first code-graph index of a busy machine is a third faster.** The code graph writes
  its cached facts two at a time: beside 24 busy loops the index of this repository took 5.4 s
  where it took 8 s, the idle one unchanged at 2 s.
- **The affected tests are named as `jk test -S` takes them.** `affected_tests` and
  `jk selective` name a test file with a helper type by its directory, not the type, and the
  member's own directory `./.`, not `.`; both selected nothing before.
- **A workspace has one TypeScript host.** A check, pass or refactoring proof that finds its slots
  taken (a small machine offers one) waits for it instead of starting a second, cold host, so a
  rename's proof answers from the warm program whatever else the host is doing.
- **Two jk versions on one home keep each other's cache.** A cache prune no longer deletes another
  version's action records (a record of another format) an hour after it ran, nor the blobs they
  name: they go by age alone.
- **A run another jk version recorded is skipped, and said.** `jk history`, `jk results` and
  `jk details` list the readable runs with one info line (`-v`, `-O jsonl`); `jk history show` of
  it names another version; `memory.json` keeps that version's samples instead of losing them.
- **A rename's or signature change's `check` runs the tests that use what it changed**, not the
  whole suite: the test containers the code graph links to it, or the members' tests when it links
  none (said). It answers `N tests in M containers that use X passed in T s`; tests cut at the
  limit (`[agent] check-limit`, 90 s) lead the answer with `Tests did NOT finish` and their call.
- **In CI the project chooses the jk.** With `CI` set, a project whose form the installed jk does
  not read as it is runs the newest release that does, from the signed release index, fetched
  beside the installed one (which stays current), with one line saying which; a retired form fails
  with `run jk locally and commit the regenerated files`. A version an earlier jk or installer put
  in the home records no `FORM` and no longer verifies: run the installer again (or delete
  `~/.jk`). The action cache starts cold once (its keys now name the record format).
- **A Go package that passed is never cut as hung.** Its bound ends at go's `ok`/`FAIL` line, a
  binary already gone gets a grace for its result, and a cut that loses the race to a pass is void.
- **A build after a workspace's pack manager was replaced no longer fails with "worker pool is
  shut down".** The worker pools jkd's workspaces share are jkd's, shut down when it stops; before,
  the last manager to shut down closed them, so when the only workspace's manager was replaced
  (its output tree moved) every later build of any workspace failed each worker step with that
  error until jkd restarted. Nothing to delete.
- **jk updates itself in the background.** The daemon checks the signed release index, fetches,
  verifies and stages a newer release, and swaps it in when no job runs; the next invocation says
  `jk <new> (was <old>)` once, and a release that cannot reach its daemon (twice, where the old one
  can) is rolled back and skipped. Off with `JK_AUTO_UPDATE=0`, `auto-update = false` under
  `[config]`, offline, or `CI` set. Every change to what is current runs under one lock and one
  journal, the installers' included (`jk self activate`); the background update fetches only from
  the built-in site and keys and the home's `[release]` config, never the environment. A version
  without the installers' signed record is never made current: run the installer once to make
  the home's current version one the update can roll back to. Only a jk installed in a home
  updates, recovers or rolls back that home; one whose `JK_HOME` names another leaves it alone.
  `jk self update --into-home` is gone: install into a home with the installer.
- **A job that failed before any member ran says `Failed to build project`**, not `Failed to build
  build`.
- **A project records its form, and jk keeps it current.** `jk-lock.toml` opens with `form = 1`,
  and jk's `AGENTS.md` marker with `form=1`: the shape of what jk writes into projects. A newer jk
  rewrites a lock and agent wiring of an older form by itself at the next build, offline too, with
  one notice line (`rewrote jk-lock.toml, AGENTS.md for form 1 (jk 0.74.0): commit them`); an older
  jk meeting a newer form asks its daemon to update now (`daemon/update`): the background update's
  site, keys and rules, a release of that form or newer, swapped in once no job runs (the wait is
  said on stderr), then the command runs again; the site is asked at most once per ten minutes.
  `jk mcp` never updates mid-session. Only what is jk's is
  rewritten (a file holding jk's entry): no file appears for an agent the project was not wired
  for, and a deleted one stays deleted until `jk agents`; a repository with no `jk.toml` gets no
  lock, and its wiring is rewritten alone by its next job, on the same notice line, its `AGENTS.md`
  marker the record. A rewrite is all or nothing (a file jk cannot read, edit or write leaves every
  file and the form, with a warning naming it, said once per daemon and cause), and the `AGENTS.md` marker is written last, by `jk
  agents` too, so no form is claimed for files that do not carry it (the lock's form line only
  follows a marker at this form); it keeps each file's
  indentation, line endings and spelling, reads every edit back and refuses one that changes
  anything of yours, changes only the arguments of jk's server entry (your `command`, `env` and
  other keys stay),
  reads the marker again just before each write and takes a machine-wide lock per project (another
  jk's newer section stops it), and leaves markers that are
  not one pair, a marker quoted in a code block, a form that is not a number and a file linking out
  of the project as they are, saying why under `-v`. Over MCP the answer of whichever tool ran the
  job ends with the notice. An older jk never rewrites a newer form's wiring: `jk agents` (and
  `-R`) refuses a project whose marker or lock is newer, or whose marker's form is not a number, and `jk agents -g` a home whose
  `agents.json` is (whose form an older jk never lowers). A lock that does not parse (an unresolved merge) is never rewritten by a build, and every
  build warns, naming its first bad line and `jk lock`. On CI (`CI` or any of the usual services'
  variables: `GITHUB_ACTIONS`, `GITLAB_CI`, `JENKINS_URL`, `TF_BUILD`,
  `TEAMCITY_VERSION`, `CODEBUILD_BUILD_ID`, …) or with updates off (`JK_AUTO_UPDATE=0` or
  `[config] auto-update = false`) jk brings no project file to a new form by itself,
  leaves `AGENTS.md`'s section after a build as it is, and fetches no release; a build runs from any lock this jk reads as it is, a
  lock older than that fails naming `jk lock`, and `jk lock`, `jk update` and `jk agents` write as
  always. With updates off and an older wiring each job ends with a notice naming `jk agents`: the
  one case it is run by hand after an update. Every workspace with a `jk.toml` now
  holds a lock (a Go-only or node one holds the form alone). `jk self update` no longer re-applies
  agent wirings and `jk agents --reapply` is gone: the form does it in every project, for every way
  jk was updated. After the first run, commit the rewritten `jk-lock.toml` and agent files; delete
  `~/.jk/agent-hook` if 0.73.0 left it (`docs/design/project-form.md`).

- **A shorter AGENTS.md section, and no MCP instructions.** `jk agents` writes three sentences: on
  a project of a few files read and edit as usual and run the tests once with the last edit;
  `rename` and `usages` where grep would be slow or unsure; a rename that succeeded is done (it
  compiled every use). `initialize` sends no instructions. The verdict loop, "passed before on
  identical inputs", `signature` and moves are on the skill's pages (`jk skill`). On the agent
  bench (r74b) the old section's lines and the instructions' loop each cost an agent a turn on
  small projects, and the new text cost nothing on 500-file ones. The next build rewrites each
  wired project's section.

- **A rename's mentions in prose are names, not segments of a longer token** (`jk code rename`,
  MCP `rename`): a mention is the name on its own or qualified (`Inventory.reserve`,
  `Inventory#reserve`, `Inventory::reserve`, `com.shop.Inventory`); one dotted, dashed, slashed or
  underscored segment of a longer token is none, so `also="comments"` leaves the configuration key
  `inventory.reserve.max` in a README as written, the "Left as written" line no longer counts it,
  and a string literal holding it is not listed in strings. A path to the file the rename moves
  (a Java type's `src/main/java/shop/Inventory.java`) stays a mention and is rewritten to the new
  path; a path to another file holding the name is not. 0.73.0 and 0.73.1 have the bug this fixes:
  they renamed the key with the mention beside it, and any path holding a type's name as a
  segment, another file's included.
- **`jk native` builds every program, with a `[java.native]` table or without.** Without the table it
  made only the jar and reported success. A workspace's libraries are left out; a library alone, by
  `-m`, or a workspace with no program is an error naming what to set, and `[java.native] enabled =
  false` leaves a program out. Every other verb still builds no native executable.
- **`jk native` finds the GraalVM your shell names.** `GRAALVM_HOME` or `PATH` is read from the
  shell that asked, not from the one that started jkd, and another GraalVM links the image again.
  Without one it stops before compiling and names the two commands that install one. It also stops
  there when the GraalVM is older than the code's Java level, naming both, and when `native-image`
  is a version manager's shim, since jk could not tell when the GraalVM behind it changed. A
  `GRAALVM_HOME` without `native-image` is said when the one on `PATH` is used instead.
- **`jk native` links from a directory with a `#` in its path.** `native-image` read the rest of
  the path as a comment.
- **`jk native` takes reachability metadata for the program's own packages**, no longer for those
  of the whole workspace.
- **`jk image` builds a workspace's programs.** Its library members are left out instead of failing
  the verb with `no main class`, whole or by `-m`; a workspace with no program says so once, naming
  its members. A Spring Boot image starts: it holds the compiled classes in a jar of their own, not
  the boot jar, whose classes `java -cp` cannot find, and they read their version from its manifest.
- **Spring Boot's development tools are not shipped.** `spring-boot-devtools` among the runtime
  dependencies, where `jk import` of a Maven project puts it, was in the boot jar and active in the
  image. The boot jar, the image and the native executable leave it out, with the jar types Spring
  Boot's own plugins leave out. `spring-boot-docker-compose` is left out of the image and the native
  executable and stays in the boot jar, where it starts a project's services under `jk run`.
- **`jk native` builds Micronaut applications.** Where GraalVM's metadata repository overrides a
  jar's own native-image settings (Netty's), the jar's are left out, and entries are chosen by its
  `default-for` ranges, for every project. A Micronaut image embeds the application's own
  resources (`application.yml`, `logback.xml`) and no longer initializes Logback at build time.
- **`jk native` on Windows takes the class path whole.** With a program and its Maven repository on
  different drives, the GraalVMs of 25.5 and later left the libraries out of the image without a
  word. Paths outside the machine's code page work too.
- **`jk native` builds Spring Boot applications.** It runs Spring's ahead-of-time step first,
  cached, with `[java.spring-boot] aot-args` and `aot-jvm-args`; a wrong bean definition fails there
  with Spring's error, before the image. The step is of the image's main class (`[java.native] main`
  first) and runs again when a profile's file or the JDK changes. The boot jar, `jk run` and `jk
  image` are as they were, and a table with `aot = true` is told that they start without the step's
  output. A Grails application is refused before it builds: its plugin runs no such step.
- **`jk native` and `jk image` find a Spring Boot program's main class** where the manifest names
  none, as the boot jar does.

## 0.73.1

**Upgrading from 0.73.0.** `jk self update` installs this release, or run the installer again. After
it: run `jk agents` again in each project wired for an agent and delete `~/.jk/agent-hook` (the
hook only denies other build tools now); run `jk lock` once in a project with `[java.plugins]` or
dependencies classified by platform (the lock holds plugin pins and every platform's rows). Java
test results are keyed anew, so the first `jk test` of each module runs. Nothing else on disk needs
deleting.

- **A file moved to a package's name goes into that package** (`jk code rename file:<path>`, MCP
  `rename`): `to` is a path ending in the file's extension, a directory (the file keeps its
  name), or, in Go and Java, a package's name: `example.com/shop/stock` or `com.example.stock`
  answers `Moved inventory/inventory.go into package example.com/shop/stock:
  stock/inventory.go`. 0.73.0 has the bug this fixes: an extension-less `to` took the file's
  extension, so an import path made `example.com/shop/stock.go` and importers of
  `"example.com/shop/example.com/shop"`, which built and was kept. Now a `to` without the
  extension that is no directory or package, a package outside the module, or a path whose
  first directory reads as a host is refused, naming the forms that work; a type moved to an
  import path outside its Go module (`other.com/stock.Item`) is refused too. The usages hint
  says `'<new path or package>'`. Nothing to delete; packs declare the new `fileMoves.namespace`.
- **Fixed: a hung Go test's message named the wrong time.** It said what the test case took before
  ("it took under 10ms before") while jk's bound came from its whole package's longest run, so a
  2.0 s bound read as five times nothing. The cut now records and names the package's time
  ("example.com/app/rpc took at most 408ms before"), the one the bound is drawn from. Nothing to
  delete.
- **The agent hook only denies other build tools.** `jk agent-hook` no longer adds a `usages`
  note to a search for one of the project's names: on the 0.73.0 agent bench it fired 58 times
  and was never followed. It matches only shell calls now (`Bash`; Copilot CLI's `bash` and
  `powershell`), and `jk agents` rewrites the matcher of the hook it wrote. Run `jk agents` again
  in each wired project, and delete `~/.jk/agent-hook`.
- **A rename's mentions in comments and docs are one line of information, not work left**
  (`jk code rename`, MCP `rename`): `Left as written: 2 mentions in comments or docs (c3-c4:
  README.md:12, docs/x.md:3); also="comments" renames them.`, and with nothing in code left the
  answer closes "Nothing is left in code", not "Not done". Strings in code (reflective names,
  configuration keys, routes) stay listed as work left. `-O jsonl`'s `code-rename` record gains
  `candidates`, every one whole. Nothing to delete.
- **Moves go by `rename`, and every off-list call is written out**: MCP `rename`'s card says
  "Rename or move"; `skill(topic="move")` (or `mv`, `relocate`) answers the `rename` of a file or
  a type and the `call(tool="move", …)` of a static member in two lines, not the code page; the
  code page and every answer write an off-list tool as the call that runs it
  (`call(tool="move", args={…})`, required arguments filled), never as a bare `move(…)` or a
  pointer to its card. `jk agents`' section says the same: run `jk agents` again to rewrite it.
- **MCP `signature`, `delete`, `move`, `pull_up` and `extract_interface` take `goal`** as
  `rename` and `build` do, off their cards: an agent passing it by habit was refused a call.
  Nothing to delete.
- **`usages file:<path>` says who imports the file** (`jk code usages`, `-O jsonl`, MCP
  `usages`): the files that import it, re-export it, import what it declares or import its
  package, counted by directory and by main and test sources, with their lines; the files that
  use what it declares without an import; the rename that moves it and rewrites its importers,
  where its pack moves files (TypeScript and JavaScript, Go, Java); then its anchors as before.
  Nothing imports it: it says so. Nothing to delete.
- **Fixed: a cached Java test could pass where `jk test --rerun` failed** (0.73.0 and earlier).
  Five ways: a test that found a file missing in its member (a failed open, an existence check, a
  listing) went on passing once the file was there; a file under `target/` a test read was never
  keyed; a file an earlier run left in the test JVM's `java.io.tmpdir` was read by the next; a red
  `jk test --rerun` or `jk test -S` let a later `jk test` answer an older green (and a red whole
  suite let `jk test -S` answer its own older green); and so did a run not kept (a test that read
  and rewrote a file under `target/`). A test step is now answered by
  its newest run alone (Java, Go and Node): green, kept, and what it read unchanged, or the tests
  run, and `-v` says why. Alternating two environments now runs the tests each time. A Java
  suite's key holds the names under its member's directory, a file under `target/` a test reads is
  keyed by content, each run gets an empty temp directory, and a run whose recording lost events
  is not cached. Nothing to delete.
- **Fixed: a Go `jk test --rerun` or `-F` that failed let the next `jk test` pass** (0.73.0 and
  earlier). The run was keyed apart and never recorded under the step's key, so the next `jk test`
  answered from jk's record of the last pass, and past that from go's own `(cached)`. It now runs
  under the step's key (`-count=1` goes in `GOFLAGS`, which is not keyed): a failure holds the key
  red and the next `jk test` runs the tests past go's cache too, until they pass; a pass is kept.
  After a plain red `jk test`, go's cache still answers the packages that passed. Nothing to
  delete.
- **Fixed: a red Java test suite could go green without what failed passing** (0.70.0 through
  0.73.0). Run again with nothing changed, a red suite left out the classes that had passed and
  ran the failed ones alone, so a class failing on what another left in its JVM (a system
  property) passed and `jk test` exited 0 while `jk test --rerun` failed; a red suite now runs
  again whole. And a `jk test --rerun` that went red after a green result was stored no longer
  lets the next `jk test` answer green from the cache (Java and Node tests; for Java the failed
  class was also missing from its report): a key gone red stays red until what failed passes in
  a run that runs it. Nothing to delete.
- **Path dependencies**: `lib = { path = "../lib" }` in `[java.dependencies]` builds another jk
  project outside the workspace from its source. jkd includes it in the workspace as `@lib`
  (member/read's new `includes`; `workspace.Include`): compiled and jarred through the same
  actions and cache as a member, its tests never run, its outputs under `target/@lib/`, its
  dependencies in the member's solve as a sibling's, its own section in `jk-lock.toml`. A missing
  directory, one without a `jk.toml`, and a path onto a workspace member are refused naming the
  fix. Nothing to regenerate unless a project declares one: its next build relocks.
- **Git dependencies**: `lib = { git = "<url>", tag = "v1.0.0" }` (or `branch`, `rev`, and `path`
  for the project's directory in the repository) builds a jk project from a git repository as a
  path dependency is built. jkd fetches it with the system git (no account configuration, no
  credentials of jk's; a URL holding one is refused) into `<home>/cache/git`, checking every object,
  writes the commit's tree from git's objects (no attributes applied; links and names that would
  leave the tree refused), checks it on every use, pins the reference to its full commit and tree in
  the lock's new `[[source]]` rows, and builds that commit whatever the reference names later;
  `jk update` moves the pin. A frozen build of a pinned commit needs no network. `verify-signed`
  is refused. A tree holding a name some supported file system would not keep as written (`ab:c`,
  `CON`, `dir.`, `PROGRA~1`, a decomposed name) or past 1,000,000 entries or 16 GiB is refused; on
  a file system with coarse timestamps or no change time the tree is hashed on every use. Nothing
  to regenerate unless a project declares one.
- **Composite builds**: `[java.includes] platform = "../platform"` includes another jk workspace;
  a dependency on one of its members' `group:artifact`, direct or through a published artifact,
  builds that member from source instead (`@platform/<member>`), everywhere in the build (inside
  another include's members too), its tests never run. A version written that differs from the
  member's is stated as a warning; two included members serving one coordinate are an error, and
  two includes that need each other a cycle named. A changed file of an included project selects
  its member and their dependants in `jk selective` and the affected tests.
- `jk update` with no name moves every pin again, git dependencies' too: a package it found a
  newer release of made the update one of that package alone.
- `jk selective --since <rev>` measures from the revision again (the flag never reached jkd);
  `--affected-since` is gone. Nothing to
  regenerate unless a project declares one.
- **A third-party build plugin may be pinned by Maven coordinate** (`[java.plugins] hello = {
  coordinate = "com.example:hello-plugin:0.1.0", sha256 = "…" }`): fetched at the pinned bytes only,
  trusted by them (`jk trust plugin sha256:…`, as a path pin), and locked with its closure. Every
  third-party plugin's `[[plugin]]` row now carries `closure`: each other jar it runs on (its POM's
  runtime closure, or the plugin SDK it compiled against) by digest, fetched and loaded only at those
  bytes; a repository re-publishing one under the same version is refused naming the pin and `jk
  update <plugin>`, and a frozen lock that does not cover a declaration is refused naming `jk lock`.
  The SDK floor is no longer a set of `plugin`-scoped `[[artifact]]` rows. A project declaring
  `[java.plugins]` runs `jk lock` once (its frozen build says so).
- A Java project's `jk-lock.toml` holds every platform's artifact of a dependency whose
  classifier names the platform (OpenJFX, netty-tcnative's `${os.detected.classifier}`), each row
  marked `platforms = [...]`: a lock made on Linux builds frozen on macOS and Windows, and a build
  takes its own platform's jars. `[java.resolve] lock-platforms` narrows the platforms a lock
  covers (all six by default); a frozen build on one it lacks fails naming the artifact and
  `jk lock`. A lock of OpenJFX 27 asks Central 64 more requests and 37 MB more (the other
  platforms' jars publish no `.sha256`); a project without such a dependency asks for nothing more.
  Run `jk lock` in each project with a platform-classified dependency.
- A sibling's edit no longer reloads the annotation processors of a module that finds them on its
  classpath (Lombok): a sibling ABI edit there took 159 ms and takes 80 ms. A save that renames a
  file over itself keeps the cached plan (a body edit in three members: 65 ms to 37 ms), a
  retargeted link does not, and the pack host's end-of-run trim waits a second for the next
  command. Nothing to delete.

## 0.73.0

**Upgrading from 0.72.0.** `jk self update` installs this release, or run the installer again. After
it, run `jk agents` again in each project wired for an agent: the tool list gained `signature`, the
section text changed, and the hook's `--rename` option is gone (an old wiring's hook exits 64 on
every call until it is rewritten). `jk code rename --no-check` is gone: drop the flag. Nothing on
disk needs deleting.

Also: 0.72.0's `jk self update` links no `jkx`: after it, `~/.jk/bin/jkx`
appears at the next update or rollback, or run the installer again to have it now. The shell hook's
cache under `~/.jk/activation` is rebuilt whenever it no longer answers: nothing to delete.

**Added.**
- **A rename lists the old name written in a string** (`t.Fatalf("Reserve(%d) = %v", …)`,
  `"Ledger.post(%s)"`) in Go, Java, TypeScript and JavaScript files, as "In strings", apart from
  the uses; `also=strings` applies them and runs the edited members' tests. A function's rename
  reads comments too (its call, its package's qualifier) and edits its doc comment's leading name.
  With nothing left the answer says no string or comment writes the name, and names only what it
  did not search. A candidate on a line the rename edited can now be applied with `also`.
- **A hung Go test is cut early and named.** `jk test`, `jk build`, MCP `build` and a
  refactoring's proof stop a package whose tests run past 90 s, or five times the longest it took
  before when that is longer (6 minutes for a package never timed), not after Go's 10 minutes; the
  other packages run on, and go test's own cache is untouched. The verdict names each test still
  running, how long it ran against how long it took before, and the line it is blocked at (on
  Windows, the test without the line). A `-timeout` in `GOFLAGS` is yours and wins. Test
  histories recorded before this change may hold a hung run's ten minutes as a package's time:
  delete `~/.jk/journal/workspaces/*/test-history.jsonl` to drop them.
- **`jkx`**, beside `jk`: `jkx <tool>` is `jk tool run <tool>`. The installers, `jk self update` and
  `jk self rollback` link it (on Windows a hard link, which carries `jk.exe`'s signature); the
  Homebrew formula links it and the Scoop manifest makes a shim.
- In a Java project the shell hook also sets `GRAALVM_HOME` when any GraalVM with `native-image` is
  installed, whichever JDK the project uses. A pack declares this on a toolchain feature
  (`activate`, `supplement`: `protocol/schema/pack-describe.schema.json`).
- **The shell hook needs no daemon.** A prompt reads the workspace's cached activation under
  `~/.jk/activation`, else asks a running daemon, else computes it in its own process; it never
  starts a daemon. 0.72.0's hook did nothing while no daemon ran.

- **`rename` of a `file:` address moves the file** (`jk code rename file:src/util/DateUtils.ts
  src/util/date/DateUtils.ts`, MCP `rename`): TypeScript and JavaScript rewrite every specifier
  naming it (and the moved file's own) from the language service of the warm TypeScript host,
  spelled as each importer wrote it, `paths` aliases kept; a directory moves too. A Go file moved
  to another directory moves its declarations to that package (below). A TypeScript move is
  proven by the host in a second or two (every import resolving as before, no new error in a
  changed file), else by the check build; a failed proof restores every file. Other mentions of
  the old path are listed for `also`.
- **A Go type moves to another package by rename to its qualified name** (`jk code rename
  inventory.Inventory stock.Inventory`, MCP `rename`; `move` of a type answers with that call), with
  its methods and constructors (`New`, `New<Type>`), into an existing package or a new directory;
  a Go file moves to another directory by `rename file:`. Every use is requalified and each file's
  imports fixed, from go/types; proven by a build, else every file is restored. An unexported name
  cut from its uses, an import cycle, a clash, a file this platform does not build, cgo, and a
  moved file's `//go:embed` or `//go:generate` are refused with what to try. The pack contract's
  `graph/extract` gains `moveType` (answered with edits, moves, creates, deletes and notes), the
  rules `typeMoves`; `fileMoves.inDirectory` is gone.
- **A Java type moves to another package the same way** (`jk code rename
  com.acme.inventory.Inventory com.acme.stock.Inventory`, MCP `rename`), with its nested types, into
  the new package's directory under the same source root; a Java file moves to another package's
  directory by `rename file:`, its types with it. From javac's attribution of the workspace: the
  package declaration, every import naming the type, its nested types or members (single-type,
  on-demand, static) changed or dropped, an import added where a use reached it through its old
  package, qualified names and Javadoc links, an import of a lookalike the move would shadow or make
  ambiguous, the moved file's imports of its old package's types, module-info's `exports`, `opens`,
  `uses` and `provides`. Proven by a build of every member touched, else every file is restored.
  Refused with what to try: a package-private type or member cut from its uses (either way), an
  override that would stop overriding, a file of several top-level types (moved whole by
  `rename file:`), a nested type, the default package, a clash, another member's package, a
  generated source, a Kotlin, Groovy or Scala source naming it, a rename with the move. The moved
  name's other spellings (a string, a properties file, a resource path) are listed for `also`, for
  every pack that names them: `graph/extract`'s answer gains `spellings`. A pack whose facts come
  with its builds answers `graph/extract` for a refactoring's change alone (it lists the method
  without the exact tier).
- **`jk code signature <function> <param>…`** (MCP `signature`, off the default list) changes a
  function's parameters at its declarations, its overrides and implementations, and every call, in
  one call: keep, remove, reorder, retype and add (`scale: number <- 1`, the argument every call
  passes, in terms of the old parameters; a position counts from 1). TypeScript, JavaScript and Go.
  Proven by the check build and the compiler's references, or every file restored; uses it cannot rewrite (a value, `.call`,
  a spread) are listed as not done. AGENTS.md's section and an MCP session's instructions
  name it in a Go, TypeScript or JavaScript workspace. It reads the files it edits whole, under no
  indexing time limit, and a parse cut short anyway refuses saying so.
- **`signature` changes Java methods.** The same request forms as Go and TypeScript (keep, remove,
  reorder, retype, add with the argument every call passes) edit the declaration, its overrides and
  implementations (a record's, an anonymous class's), every call javac bound (through `super`,
  `this`, an outer `this`, with type arguments) and each `{@link #m(int)}` naming its parameter
  types. An overload is named by its types (`Area.of(Shape,Shape)`); its other overloads must keep
  their uses. A new parameter is written `final` where every parameter is. A varargs parameter
  becomes an array (`new T[] {a, b}`) and back; a call whose one argument may be the array itself is
  listed as not done. Refused with the call to make: a method reference where the change moves the
  parameters, a constructor or a record's, `toString`/`equals`/`hashCode`, a generated source. A
  change of an interface's abstract method compiles every member (a lambda implements it unnamed);
  refused, it says so. The Java pack's refactoring rules say `signatures`: rebuild the pack.
- **`signature` finishes more changes in one call.** A destructured parameter is kept by its
  position or its pattern, a Go parameter written as its type alone by its implementations' name;
  a refusal lists the declared parameters and how to keep each; an argument the calls cannot see
  (the new parameter itself) is refused before any edit. Go files gain and lose the imports the new
  list needs, an address may use an import's name, and generated mocks change with the interface.
- **The TypeScript host proves a rename, a signature change or a move itself**, with no build and no
  tests: it type-checks again the files the change can reach in its warm program and requires no
  error the tree did not have (a move: also every import resolving as before). Where it cannot tell,
  the check build proves it as before. The pack contract's `prove` carries the change's edits and
  moves; `proof` replaces `moveProof`, and a descriptor's refactoring rules say `proves`.
- **A refactoring's answer ends in one line** saying that nothing is left and why (the compiler finds
  no use of the old name; every declaration and call edited; no file spells the old path), which
  other declarations keep a renamed name, and what was not searched (strings, names built at run
  time, files jk does not read).
- **A rename on a busy machine is no longer refused for problems the compiler never reported**:
  an edited file whose graph parse its time limit cut short is parsed again whole before the
  proof judges it.
- **`jk code rename env:OLD NEW`** renames an environment variable everywhere it is set or read by
  its literal name (`.env`, compose, workflows, Go, TypeScript), proves the edits from the graph,
  and lists the places matched only by name as candidates (`--also`).
- **A rename follows templates and lists comments.** A template's expressions (`${account.owner}`,
  `th:field="*{owner}"`, Go's `{{.Total}}`) are uses by name in the graph; `rename` takes one its
  tests need, and one read off a value named for the type (`account` for `Account.owner`) at once.
  Comments naming the symbol (`Ledger.post`, `{@link Account#getOwner}`, `[Statement.Total]`) are
  listed apart and applied with `also=comments`; a doc comment opening with the old name is edited.
- **Route requests through client wrappers.** A function or method that requests its parameter
  (`api.get(path)` over `fetch(base + "/api" + path)`, Go's `call(method, base+"/api/orders/"+id)`)
  is a client wrapper: the routes its callers pass, in any file, link to the server's route with
  the wrapper's prefix and method. Go clients also read `url.JoinPath` and `path.Join`.
- **Vue single-file components are in the code graph.** A `.vue` file's `<script>` and
  `<script setup>` blocks are read as TypeScript or JavaScript in place, and the component declares
  itself (its module's default export). With the project's own `vue-tsc` installed, the TypeScript
  host reads components as `vue-tsc` does: uses in their scripts and templates are bound by the
  checker at their places in the `.vue` file, `usages` and `rename` reach them, and importing
  `./X.vue` is no longer a "Cannot find module" problem. Without it (or on TypeScript 7), components
  keep the parser's facts and answers say why they are not complete. Delete `~/.jk/graph`.
- **Route links through deeper clients.** A request through a method a class inherits
  (`this._get(path)` in a class extending another module's default export, whose `_get` hands
  the path to `_request` and `fetch`) and through Go helpers given `fmt.Sprintf` of a path
  constant (`pathRepo = "%s/api/repos/%d"`, the leading `%s` the base address; `url.Parse` and
  `.String()` between) links to the server's route. On Woodpecker CI 88 of its 131 API routes
  gain a web client use and 77 a Go SDK use; none had one.
- **Requests written as text are route uses.** A string written whole as a method and a URL
  (`"GET http://shop.test/api/orders"`, a fake fetch's key), a table row of a method and a path (a
  Go test's `{"POST", "/api/orders", body, 201}`, `["GET", "/orders/7"]`, `{ method, url }`), and
  a curl command or a `GET /path` in a Markdown file or a shell script link, inferred, to the route
  they fit, so `usages route:…` lists the test fixtures and README examples a route's move has to
  change. Delete `~/.jk/graph`.
- **A route address that names no route answers with the routes it reaches.** `usages
  route:/api/orders` (every method) and `usages route:GET /api/orders/7` (a concrete id) list the
  routes a request of it would link to, with their uses, instead of "No node matching".
- **Page globals** (`global:NAME`): `window.NAME = …` in a string a server renders (a template)
  defines it, inferred; the browser code's `window.NAME` reads it (names written as constants:
  `WOODPECKER_USER`, `__APP_STATE__`).

**Changed.**
- **A no-op build does less disk work, most on Windows.** A cache hit no longer rewrites its task's
  pointer when it already names the record, a staged write on Windows no longer opens the file twice
  to set a mode it has, and a remembered toolchain's home is checked by name: a 40-member Java no-op
  went from 354 to 235 ms on Windows and from 58 to 50 ms on Linux.
- **`signature` is on the default MCP tool list.** An agent calls `signature(address=…,
  params=[…])` by name, as it calls `rename`, in a project whose harness changes parameters (Go,
  Java, TypeScript and JavaScript); `call` and `skill` reach the other tools. Its card
  teaches the request form in one neutral line that Go, Java and TypeScript all read, with several
  addresses in one call. The `AGENTS.md` section is one line per operation with the call to copy
  (the shell's verb in parentheses), signature's in the task's words. On the agent bench Sonnet,
  which never reached signature through `call`, called it in 3 of 3 runs and the series took 21%
  fewer tokens. Run `jk agents` again in each wired project (a build also rewrites the section).
- **The agent hook nudges less, and says the call.** `jk agent-hook` names the exact `usages` call
  in one line (`jk: usages(address="deleteStoredLogs") lists every use the compiler binds, in one
  call.`, 87 bytes where it said 398), once per name per agent session, for each name of an
  alternation (`A|B`, `-e A -e B`); never for a file name, an exclusion or a later filter in a
  pipe, a command that edits, builds or tests, or a name the workspace does not declare (read
  from jkd's last graph state on disk, without a daemon). Replayed over 21 recorded Woodpecker
  runs: 32 nudges (12.5 KB) became 26 (2.6 KB), none a file name, an edit or a repeat. `--rename` is
  gone from the hook: run `jk agents` again in each wired project (`jk self update` re-applies
  the wiring).
- **A cut usages answer names every file.** Past its budget, `jk code usages` and MCP `usages` list
  every file with its count of sites (and their lines while they fit) before the rows of who uses
  it, and the first line says what was cut and the call that gives it all (on a 500-file Java
  project the default answer named 47 of 64 files; now all 64). The code tool takes `token_budget`
  for that call. Top-level code in a test file (describe and it callbacks) counts as a holder in
  tests: a TypeScript answer said "0 in tests" while listing three test files.
- **`signature` reads a parameter written in another language's form.** On a Go method
  `ctx: context.Context` or `context.Context ctx` is `ctx context.Context`; on Java `name: Type` and
  `name Type` are `Type name`; on TypeScript `name Type` and `Type name` are `name: Type`. The answer
  says how it read one; a form that reads two ways there is refused with both and the call to make.
- MCP `build` no longer takes `affected` (every call with it was refused) or `deadline_s` (read by
  nothing); a test holds every argument a job tool advertises to what jkd runs.
- **A rename or a move runs no tests: the compile is its proof.** `jk code rename`, MCP `rename`,
  `move` and `code` answer once every member the edit reaches compiles, and say the tests were not
  run and which call runs them (on commons-lang a rename of `StringUtils.isEmpty` took 92 s, 81 of
  them its 95,939 tests). While uses matched by name only remain the edited members' tests still
  run, under 90 s, and choose between the attempts; the answer says why. `--check` / `check=true`
  runs them always; `jk code rename --no-check` is gone. A change of parameters says it may change
  behaviour and the tests were not run. A small edit set's answer shows each changed line as it now
  reads (`path:line  text`); a wide one lists each file's line numbers.
- **`signature` takes a rest parameter's every one-meaning spelling, and each refusal ends with a
  call to copy.** A rest parameter redeclared without its dots (`alias: string[]`, Go's `parts
  []string`) takes each call's arguments as one list (`[a, b]`, `[]string{a, b}`, a spread one as
  it is); the reverse spreads the list a call passed. `<- alias`, `<- ...alias`, `<- [...alias]`,
  `<- ...3` and `<- [...3]` read the same. A refused list says what was not understood and the
  corrected call in the asking channel's form, through the `code` tool as `code(verb=…)`; a name no
  call sees, where a rest parameter goes unused, is offered that parameter. `jk move`, `jk code
  mv`, `jk code move file:…`, MCP `move` of a file and `code(verb="move")` answer with the `rename`
  of its `file:` address that moves it.
- An anchor's uses list sources first, then tests, then documents and scripts, so an answer the
  budget cuts keeps the code; a use in a file with no declaration around it is written once
  (`README.md:24`, not `README.md  README.md:24`). An anchor nothing uses says what was searched
  ("no use found in the 26 files the graph read (19 code)").
- **A field's rename takes the parameters and locals assigned to it** (`rename`, `jk code
  rename`): a constructor's, a setter's or a builder's parameter (or a local) of the field's name
  whose whole value is assigned to it (`this.owner = owner`) is renamed with it where the new name
  is free in its scope, and so is a record's compact constructor's parameter, which the
  component's name declares (that rename failed before). The answer says so, `With it: owner →
  holder (parameters of Account(String,long) and Account.setOwner(String), assigned to it)`, and
  names each other one of that name in the type it left, with why. Java and TypeScript (a pack's
  companion with `assigned`); not Go, whose exact facts have no locals.
- **A passing verdict says what holds, then how it was verified** (MCP `build`, `jk results -A`):
  `OK test shop · type-check and 2882 tests pass, 12 skipped · 41 ran now; 2853 passed before on
  identical inputs`, and when nothing ran `all passed before on identical inputs`, where it said
  only `up to date` (read by agents as not checked: they ran the tests again by hand). The
  results file says `(12 total; 12 passed before on identical inputs)` and the settle line, held
  to 80 plain columns at any count or duration, `Tests passed before, same inputs`, `Built
  before, same inputs`, `Built 3 members, 2 unchanged`, never `up to date`, `served from cache` or
  `not re-run`. A test the test tool answered from its own cache (go
  test's `(cached)`) counts as passed before, not as run (`fromCache` on a test container), and
  so does a case jk replayed under a suite whose test files report alone (Vitest, Jest), where the
  whole suite counted as run. A build's verdict counts its tests too.
- TypeScript's exact tier reads a file where an editor does: the member's project, the projects it
  references (a solution's `tsconfig.app.json`), the nearest project that includes the file, else
  an inferred program of the member's loose files (an `eslint.config.js`, a `components.d.ts`)
  with the nearest configuration's resolution. Their uses of the project's symbols are bound; a
  member with no `tsconfig.json` is read in an inferred program too. Only a file no program reads
  stays syntactic, named. A pass on a Vue member's TypeScript alone no longer parses the member
  again (Woodpecker CI: 575 to 65 ms, 210 MiB less).
- **Go route groups follow scope**: a group variable redeclared in a nested block or closure is
  another group, and `Group("")` carries its receiver's prefix (Woodpecker's
  `/api/repos/{}/cron/{}` was `/api/repos/cron/{}`: 36 of its routes had wrong paths).
- **The Go exact pass reads a member as its builds do**: its `[go] tags`, `trimpath` and `cgo`,
  handed with each `graph/extract` (Woodpecker's `tags = ["test", "sqlite"]`: 46 problems to 8).
- **`undefined: X` names an excluded file**: when a file of the package declares `X` behind a
  build constraint that custom tags would satisfy, the error names the file and the tags, and
  `[go] tags`. No tag is guessed.
- **Transitive usages put the main sources first**: an answer past its token budget lists every
  caller (or dependent) in the main sources, then says how many in tests it left out and the
  budget that lists them (`token_budget=N`, CLI `--budget N`); "Complete" stays about the facts.
  A transitive answer's default budget is 4,000 tokens (was 2,000; a direct answer's stays 2,000).
- **An unknown test suite is refused by jkd in every pack's words**: a pack answers the suites no
  member has (`PlanResult.unknownSuites`, with `suites`), and the refusal lists the suites there
  are; a name that reads as a test container or case (`-s StringUtilsContainsTest`) gives the
  selection that runs it (`build(tests=[…])`, CLI `-S`), and `-s guard` points to `jk guard`. A
  suite unknown beside a known one is now refused too.
- **A question after an edit waits for the compile that verifies it**: as long as the member's
  last such compile took and a quarter more, between 3 s and 8 s, and 8 s when none is known yet
  (was 2 s); past that the answer leads with it (before its first line, and as `lead` on
  `-O jsonl`): the changed files match by name only, and `build(jid=N)` waits for the compile.
- **What the project's ignore files name is no source for the graph**: a bundle or build output a
  `.gitignore` names (Vite's `web/dist/assets`, tsc's `dist/`) no longer keeps every `usages`
  answer "Not complete" (116 such files did on Woodpecker CI). An ignored file a build compiles
  still counts as unread when a pack says so (the Go pack's exact pass, a fact report). `.gitignore`
  is read as git reads it (`dir/**` keeps `dir`, so a negation inside takes a file back; `[!…]`;
  escaped blanks), repository or not. A file that names no symbol counts against an answer only
  in the symbol's language: two `vite.config.ts` kept every Go answer on jk's own tree incomplete.
- **Shorter MCP tool cards**: `goal`'s description says once what it said twice, and `skill`,
  `usages` and its `address` lose repeated words; no parameter goes. The default `tools/list`
  2,711 to 2,608 bytes (2,639 to 2,536 pinned); every tool 14,886 to 14,711.
- **`target/` ignores itself**: jk writes `target/.gitignore` (`*`) when it sets up a project's
  output tree, so `git status`, ripgrep and an agent's Grep and Glob no longer list jk's results,
  reports and binaries. (A plain `grep -r` or `find` still does: they read no ignore file.)
- **An OK verdict names the checks that ran**, run or from the cache: `OK test shop · type-check,
  vet, 15 tests · 2.1s` over MCP and `jk results -A`, `checks` in `-O jsonl`'s outcome, `checks: …`
  in `jk-results.md`. They are the packs' labels for their steps of stage `check`; the node pack's
  type-check moved to that stage from `compile`. An agent that saw the type-check pass with the
  tests no longer asks for a check run (a turn in two of three poly1-env runs of the bench).
- **The MCP instructions point at AGENTS.md** in a project whose `AGENTS.md` holds jk's section:
  one line (106 bytes) instead of the playbook (918), which the section already carries and the
  host showed again on every turn. The section gains the two facts only the instructions had:
  `rename` first, and `skill(tool=…)` for the tools off the list. Run `jk agents` (or a build) to
  rewrite the section.
- **`diagnostics` is off the default MCP tool list** (2,985 to 2,711 bytes a request): no agent of
  some 70 TypeScript bench runs called it. A verdict's `+K more:` line names the call that gives
  every problem, `skill(tool="diagnostics", args={…})`; `jk results -A` is unchanged.
- **A kind's anchor listing names the use sites.** `jk code usages 'route:*'` and MCP `usages`
  of `route:*`, `env:*` or any anchor kind give each anchor's uses as file:line with the enclosing
  declaration (5 an anchor, 40 in all, the rest counted), not only counts; `jk code usages` now
  answers a kind's listing at all, and `-O jsonl` emits every site.
- **A build keeps going past a failure**: every failure that does not depend on another (independent
  members, a TypeScript type error and a failing test) is in one verdict, and the steps a failure
  kept from running are named with why (`N not run: …` in the agent report, a line in
  `jk-results.md`). `--continue` is gone; `--fail-fast` stops at the first failure.
- **A red verdict says what to run next**: how many members passed of the total, which failed, the
  call that reruns only the failed tests (`build(kind=test, tests=[…])` over MCP, `jk test -S …`
  in `jk-results.md`, the `rerun` of `-O jsonl`'s outcome, one hint on a terminal), then the same
  call again, whose passing members replay from the cache. Java's `-S <class>#<case>` takes a
  case as a run names it (`adds()`).

- **`jk code rename` takes, in one call, the uses its proof needs**, for a symbol and an `env:`
  variable alike: when the planned edits fail the build, the compiler's references or the tests,
  it tries once more with the uses matched by name only and keeps that, listing each one it took,
  if it proves and its tests pass or fail less. Only a failed proof restores the files; failing
  tests keep the rename with their verdict. A TypeScript
  string literal type naming a property (`C["k"]`, `Pick<C, "k">`) is an exact use, renamed with
  the rest. Delete `~/.jk/graph`: a stored graph keeps those keys as inferred until their files change.

**Fixed.**
- **`jk test --rerun` and `-F` run Go tests.** They skipped jk's record of the test step, but go
  still answered every unchanged package `(cached)`; the step now runs `go test -count=1`.
- **Maven projects built with Maven work on macOS and Windows, and from a module's directory.**
  The project's `mvnw`/`mvnw.cmd` and SDKMAN's Maven are tested end to end on all three systems; a
  compile error on Windows is located workspace-relative like everywhere else; `jk build` in a
  module directory builds the reactor above it; with no pack providing the JDK, the build fails
  naming what is missing instead of "method not found".
- **A mixed Java and Kotlin or Groovy compile publishes its facts in one move.** The Java pack
  moved javac's facts into the compile's report and appended the Kotlin or Groovy facts after
  them: in between the report held the Java files alone, and a failed append could leave half a
  line. The whole report is now written beside the output and moved into place once.
- **A lock that does not cover its manifests fails the plan.** A row a locked artifact depends
  on, or the closure a plugin pins for the lock (Quarkus's deployment closure), missing from a
  lock jk reads frozen is named at once with `jk lock`, which completes it; no compile error or
  unplanned step stands in for it.
- **Offline, a Kotlin or Groovy compile asks no registry.** A locked jar the store keeps under
  the repository that served it is handed to the step from there; under `JK_PACK_JAVA_OFFLINE` a
  locked jar on no path of this machine fails the step that takes it, naming it and how to fetch
  it, and a member whose plan takes no such jar builds.
- **A registry that accepts a request and then says nothing no longer holds a build for ten
  minutes.** jkd's fetches for a pack fail after a minute without headers, or without a byte of
  the body, naming the URL, and the resolve asks the next repository; a pack's resolve or plan
  that jkd hears nothing of for a minute is said in jkd's log and as a note (`-v`, agents) with
  the URL it waits on.
- **A resolve that no repository serves names every repository it asked.** When one repository
  refuses a coordinate (HTTP 429, a 5xx, no answer) and the next misses it or refuses too, the
  error lists each repository with what it said, not only the last one's answer.
- **A JVM tool a plugin forks (R8 for `--minified`, a generator's main, Quarkus' and Spring's AOT)
  is bounded by its step's memory lease**: `-XX:MaxRAM` of the lease and a 70 % heap, as the
  pack's own JVMs, unless its arguments set a heap. It took a quarter of the machine's memory
  before (R8 committed 1.04 GiB against a 704 MiB lease). A tool that runs out of that heap runs
  again on twice the memory, at most three times, and the next run starts there.
- **A pack host or worker is no longer launched into a memory squeeze it is known to die in.**
  When the machine has less available than the process is remembered to need beside its reserve,
  idle hosts and workers are shed and the launch waits (its step says it is held for memory), at
  most two minutes, then starts at its remembered size saying why; never smaller.
- **A pack host or compiler JVM that runs out of Metaspace is no longer run again on a doubled
  heap**, which cured nothing. jkd reads what ran out from the JVM's last words: the heap climbs as
  before; Metaspace is retried once with the launch's own `-XX:MaxMetaspaceSize` doubled; the
  compressed class space, direct buffer memory, native threads and the array limit, or a limit you
  set yourself in `JK_PACK_HOST_JVM_ARGS`, fail at once naming what ran out and what to change.
- **A build answered from the plan cache starts no pack host.** A job warmed its pack's
  toolchain catalog beside its plan by starting the pack's host, even when the plan needed none:
  while the catalog on disk was stale or its last ask had failed (offline), every no-op build began
  a JVM start that the job's end then stopped. The warm-up now waits for the job's first call to
  the host.
- **`target/jk-anchors.md` no longer names a place an edit after the build fixed.** The file is
  written once the refresh after the build is done; when the next edit (a rename's `also`, say)
  landed in between, the file kept listing the places it had edited until the next build. It is
  now rendered from the stale record as it is written and rewritten when a later refresh drops one
  of its places, and applying an anchor rename's candidates refreshes the graph before answering.
- **An agent's first graph question keeps the type-checked facts the shell's build read** when
  the two environments differ only in PATH, HOME or proxies. The Go pack's facts are now keyed on
  what the go command resolves the environment to (a pack says so with `graph.envIdentity`; it
  answers `graph/extract` with `identity`), not on the variables' values. On Woodpecker CI the
  `jk mcp` session's first `usages` set the facts aside and answered "0 verified" from syntactic
  facts. When the settings do differ, the answer says the facts were read in another environment.
- **TypeScript's type-checked facts are keyed on no variable of the asker's environment**, which
  none of them depends on: a session that sets NODE_PATH keeps them and runs no second pass. A
  pack's `graph.env` left out now hands its pass no environment, not its `planEnv`.
- **A plugin's floating tool version no longer fails the lock on a release hours old.** A `^…` or
  `latest` tool coordinate (Quarkus's `quarkus-bootstrap-core`) lands on the newest release a
  repository serves: one Maven Central lists before Google's mirror carries it, while Central
  refuses this network, is passed over for the one before it, with a warning naming both; an exact
  version is never replaced. While Central refuses, version lists come from the mirror even when
  Central answered one earlier that day, as the docs said.
  A tool fetched as its runtime closure (Quarkus's bootstrap) needs its whole closure served:
  Central answering the root's POM and then refusing a jar of the closure no longer fails the
  lock; the root and the coordinates floating with it fall back together.
- **An agent's `build()` runs in the agent's environment**, as `jk build` from its shell does:
  `jk mcp` sends it with every request (`Jk-Env`). It ran in jkd's minimal environment, so the
  module cache, proxy and flags the agent's shell named were dropped: on Woodpecker CI the first
  `build()` after `jk build` compiled the module again and re-ran all 2,905 tests (97 s; now 1.6 s
  with nothing changed, and an edit to one Vue file re-runs `server/web` and the edited file's
  vitest suite, 16 tests, as `go test` itself would). A refactoring's check build and test run,
  `run`, and the graph's passes run in it too. An MCP session keeps the environment it opened
  with; an HTTP client that sends `Jk-Env` later with another value gets a 400.
- **The POMs `jk install` and `jk publish` wrote for a Java workspace's members were wrong.** A
  `name.workspace = true` reference to the root's `[workspace.java.dependencies]` was left out in
  every scope; a sibling the member depended on was written at compile scope whatever its table
  said (provided and runtime included), without its `optional` and `exclude`, and inside
  `<dependencyManagement>` when that section was not empty; a test-only sibling kept back by
  `[publish] skip = true` was named; the root's BOMs were not imported; and
  `[java.export-dependencies]` were left out of every POM, a single project's too. Each reference is
  now written at its locked version in its own scope, the root's BOMs are imported, and a member
  whose main, export or runtime tables name a sibling `[publish] skip = true` keeps back is refused
  with what to change. A catalog entry written as a table (`{ group, name, version }`) was refused
  by the member read; it is read. Artifacts 0.72.0 published from a workspace with catalog or
  sibling dependencies, or from a project with export dependencies, carry wrong POMs: publish them
  again under a new version.
- On Windows, stopping a pack host or worker (the TypeScript host, a JVM worker) could wait for
  ever when a write to its stdin was pending: the daemon closed the connection before it ended the
  process tree. The tree is now ended whatever the close does.
- A string key a type checker reads as a property (`{ "GET /api/orders": … }`) lost its route or
  env use once the type-checked pass landed: only the checker's own anchor fact at the same place
  replaces the parser's now.
- On Windows, `job/suspend` could suspend an unrelated process: a process keeps its parent's pid
  after that parent exits, and the pid goes to new processes. A child jk started is now suspended
  with the processes of its job object, and any other tree is walked only through processes
  created after their parent.
- After an edit to a web member whose bundle a Go package embeds (Woodpecker CI's `web/dist`), the
  next build with nothing changed ran the Go tests through go again: their tree was keyed when the
  step was planned, before the web build rewrote the bundle. A pack now names such a tree as one
  input (`tree` on an input, `protocol/schema/pack-plan.schema.json`), which jkd digests when the
  step is about to run, every other action's in-tree output under it keyed as that output.
- Once a workspace had 50 runs that did work, every run with nothing to do was pruned from the
  journal as it settled, and MCP `build` answered `FAIL … no run record` for it. The newest run is
  never pruned.
- With pnpm, Bun or Yarn, a Go module holding the web member ran its tests through go again after
  every Vitest run, and every build walked the 30,000 files of the member's `node_modules` (93% of
  Woodpecker CI's module tree, 0.2 s a build, 0.9 s after a daemon start): Vitest writes its cache
  under `node_modules`, which belonged to the Go tests' tree. The install's `node_modules` is now
  its output, judged by the manager's marker (a store digest directory may name a marker:
  `protocol/schema/pack-plan.schema.json`), and a tree input keys it as that output.
- After an edit ran only the related Vitest or Jest tests, the next build with nothing changed ran
  the whole suite again (Woodpecker CI: 140 tests). The related run's results now carry the last
  pass's other test files as replayed, and its pass is the suite's: that build replays it. The
  pack's record of the last pass changed format: the first test run after the update runs the
  whole suite.
- An answer that is not complete because a file was not read whole names the file, as it names a
  file only a parser read ("1 file was not read whole (…): web/.prettierrc.js"). It said how many.
- `jk code status` counts as partial only code files not read whole: a file only the outline
  tier read, cut off past the scanner's bound (a large `pnpm-lock.yaml`), is counted as outline
  only, as answers count it (Woodpecker CI: "3 partial" that no answer named).
- `jk code find 'route:*'` (MCP `find`) lists the anchors `usages` lists for the same address: a
  kind's glob matches an anchor's key or display name, and an anchor's id finds it. It found none
  (Woodpecker CI: 0 against the 131 routes `usages 'route:*'` lists).
- **A member that reads another member's in-tree output waits for it.** An action's input inside
  another action's in-tree output (a Go package's `//go:embed` of the bundle the web member's
  build writes into `web/dist`) is that output: the action runs after the one that writes it and is
  keyed on what it wrote. On Woodpecker CI an edit to the web UI made `jk build` race the two
  members: 3 of 3 builds warned that `web/dist` changed while the Go tests ran, one failed with
  a missing input; none since.
- **A file's exact pass follows its language.** A pack says which sources it builds
  (`graph.suffixes` in its descriptor: the Go pack `.go`, the node pack TypeScript, JavaScript and
  `.vue`), and a file goes to the exact pass of the nearest member holding it that builds its
  language: Go files in a node member (Woodpecker CI's `web/web.go`, which serves the built UI)
  are read by the Go member around it, so every Go answer there is complete. A code file no member
  holding it builds (a documentation site's TypeScript outside the node members) is one no build
  compiles: named as read by a parser only, no longer keeping a TypeScript answer incomplete.
- **The Go exact pass reads tagged mains as the go command builds them.** Files behind custom
  tags are grouped only while the tags together build, in each package, what each builds alone
  and no name twice (`man` and `generate` files of one `package main` were one pass with three
  mains). A file that declares its package's names again (a `man.go` or `docs.go` with its own
  `main` beside `main.go`, run as `go run man.go app.go`) is read as that program of named files,
  its uses bound to its package's symbols. A package whose only files are behind a tag
  (`tools.go`) is no longer a problem of the pass. On Woodpecker CI: 8 problems and 5 files not
  read whole to none.
- `usages` with `transitive=true` (`jk code usages -t`) of a top-level function (Go, TypeScript)
  answers its callers, as for a method, not everything that names it.
- `jk test -s <suite>` (and the build tool's `suites`) on node members no longer comes back green
  with no test run: their tests belong to no named suite, so the job is refused before it runs,
  saying so (exit 2).
- A test selection that matches no test is never green: `jk test -S` (and the build tool's
  `tests`) with a container no member holds fails before running, naming it, and a selection under
  which no test case ran fails after the run (exit 2); a case in one member of several still
  passes. The node pack runs a directory selector's test files with `node --test` (it failed the
  directory as a test) and no longer counts a file in which no test ran as a passing case.
- **A graph question before any build gets TypeScript's exact facts.** On a fresh daemon the
  TypeScript pass failed with "toolchain node is not bound to an install" until a build had bound
  one, and the failure stayed until the daemon restarted. The pass now takes the Node a build
  would choose without downloading (the member's request and the lock's pin, else any installed);
  with none installed the answer says so and what installs one.
- **A failed exact pass is not run again for nothing.** Its answers and `jk code status` lead with
  the failure and its reason and say what runs it again: an edit or settings change in the member,
  a passing build, a daemon restart, or, for a pass cut short (a deadline, a connection that
  closed), the next question after 30 s. Before, a project whose compiler fails on it (TypeScript
  overflowing its stack on 13,000 modules) was told "ask again shortly" and ran the doomed pass
  again every 30 s; and a question during a first pass queued a second one behind it.
- **A large TypeScript project's graph becomes exact.** An exact answer past the protocol's 64 MiB
  line (about 6,500 files as dense as typeorm's) was cut into pieces that were not JSON, and the
  pass waited for ever while every answer said "ask again shortly". The fragments now travel in
  parts ahead of the result (a `fragments` worker event; packsdk splits a Go worker's answer the
  same way), and a message past the bound fails the pass at once, saying so. A pass whose
  compiler throws (TypeScript 6 overflows its stack on an import chain of about 12,000 modules)
  is a failed pass: the answer and `jk code status` say what threw and where, `jk code status`
  no longer says "Tier exact" when no file has exact facts, and a member's line quotes the first
  problem its pass reported.
- **A first graph question is answered exact, not "ask again shortly".** A question waits up to
  3 s (was 1 s, and 250 ms on a first index) for the exact pass it started or found running,
  unless the member's last pass took longer; with no pass in flight it waits for nothing. The 3 s
  count from when the question was asked: an index that took them (jk's own tree on a loaded
  4-core host) leaves no wait after it, and a question's waits (the pass, a compile, the answer
  after it) share one deadline rather than add up.
- **A red TypeScript or JavaScript member's rerun names the failed test files and cases**
  (Vitest, Jest, `node --test`): `jk test -S 'packages/delivery/test/retry.test.ts#doubles each
  attempt'`, where it named the member, which selected no test. The command is quoted for a shell
  when a name needs it (`'app.MainTest#fails()'` too). Mocha and Angular's builder keep the
  member-wide offer.
- `jk code usages env:NAME` found no TypeScript read through a parameter that is the environment
  (`env = process.env`), no Go test's `Setenv`, and not the name in strings or Markdown. Delete
  `~/.jk/graph`: the graph's fragment format and extractors changed.
- After a body edit in a TypeScript project, the type-check and the code graph's exact pass read
  the edited file alone, not every file importing it: on typeorm the check after a body edit checks
  1 file of 3,587 and the pass reads 1 of 3,294. A change to what a file exposes (a signature, an
  export, a global, an augmentation, a file created or deleted, other options) still reads every
  file it reaches, and only those: the importers whose declaration file carries the change (a
  method added to typeorm's `OrmUtils`: the check checks 50 files, not 3,032; the pass reads 51). A TypeScript 7 project whose `tsconfig.json` changed is read with its new options
  (7.0.2 kept the first ones), and the facts of an unchanged file no longer change with the order the
  checker read the project in. The host keeps all this in memory: nothing to delete.
- The code graph left out every use of a declaration inside its own body, in every language: a
  recursive call, a method calling itself on `this` or on another value of its type, a call from a
  closure in it. `jk code usages` missed them and `jk code rename` left them under the old name, so
  its check failed and nothing was kept (typeorm's `ColumnMetadata.getEntityValue`: 86 of 92 uses).
  Delete `~/.jk/graph`: a stored graph keeps the gap until its files change.
- `jk code rename` of an overloaded TypeScript function or method renames every signature; it
  renamed one and its check failed.
- `jk activate powershell` printed nothing in 0.72.0. It prints the hook for Windows PowerShell 5.1,
  as `pwsh` does for PowerShell 7. The PowerShell hook keeps `$LASTEXITCODE`, can be sourced twice,
  and takes paths with a quote.
- The bash hook takes `PROMPT_COMMAND` as an array (bash 5.1 and later) and as a string that starts
  with `;`. The bash and zsh hooks take a jk home whose path has a quote, and an empty `PATH`; the
  zsh hook keeps `$?`. The fish hook sets and erases its variables globally.
- The hook computes a project's toolchains from the shell's environment as it was before the hook
  changed it (the `JAVA_HOME` it set for the last project no longer steers the next), and prints
  nothing in a project with nothing to activate.
- A `[java]` table (any pack's) in a home that lacks the pack says so: with `JK_HOME` at a fresh directory and the binary run from elsewhere, it said "[java]: not a jk.toml table". Now it says the java pack is not installed and that `jk self update <version>` installs the release, its packs with it (`jk pack install java` says the same). A pack put in the home's `packs` after the daemon started is named with `jk daemon restart`, and `jk pack install` of it stops (draining) a daemon that has not loaded it, so the next build uses it; before, the running daemon refused the table until `jk daemon stop`.
- A build that writes a project's `jk-lock.toml` leaves the next build of the unchanged tree nothing to do. The Java pack planned that first build over the lock as its solve made it, whose order of a package's dependencies is the order its POM lists them, and the lock is written sorted, so the published POM's managed versions came out in another order once the lock was read back and the second build wrote the POM again (`loans:java:pom` in jk-examples' `javafx-desktop`). The plan now reads the lock it writes.
- `jk cache nuke` deletes the cache only once the daemon's process has exited, and `jk daemon stop`
  says the daemon stopped only then. They returned when it answered, and on its way out it writes
  its plan bindings and digests into the cache: on Windows the nuke was refused ("Access is
  denied"), elsewhere it left a new cache behind. A nuke waits for a draining daemon's jobs to
  finish. On Windows, moving the cache or a toolchain aside waits up to 5 s for a process that holds
  a file under it, then names that process.
- A directory reached through a symbolic link (macOS's `/var` and `/tmp`, a checkout under a linked directory) is named one way in every record: jkd names the home and a job's directory by their real paths, as it already named a workspace, so `-O jsonl`, the transcript and MCP no longer carry a run's `resultsPath` by its real path beside its `detailsPath` and its job's `dir` as the shell spelled them. `jk agents`, `jk wrapper` and `jk new` standing in such a directory no longer name it back to you by its other spelling, `jk verify` rebuilds where you stand in it, and `jk cancel` of a directory finds a job started through the other spelling. A daemon service installed for a home reached through a link is named for its real path: run `jk daemon uninstall-service` and `jk daemon install-service` again.
- On Windows a run's `workspace` (`jk history`, `jk jobs`, `-O jsonl`, MCP) is named with
  backslashes, as every other record names a directory; it was `C:/…`. Runs recorded before name
  theirs with forward slashes: delete `%USERPROFILE%\.jk\journal` to have one spelling. So are the
  report's and step log's paths under `jk-results.md`'s Files, which were `C:/…` beside the
  checkout's and the stale-anchor result's `C:\…`.
- **TypeScript 7 projects answer at the exact tier.** 0.72.0 left a project on TypeScript 7.0 (npm's
  `latest`) syntactic, with a warning that it had no API. It has one, exported as
  `typescript/unstable/sync`: the TypeScript host now reads the facts from the project's own
  compiler through it (7.1's `typescript/sync` too), so `jk code`, `-O jsonl` and MCP answer from
  the compiler the build type-checks with, and nothing is downloaded. A cold pass over nest's 1,201
  files takes 4.1 s on its 7.0.2, against 5.0–5.7 s on TypeScript 6.0.3 (`docs/design/typescript.md`,
  section 8). A TypeScript 7 that exports no API stays syntactic, with a warning saying so. A
  compiler API that stops answering ends the pass within 120 s, its process stopped, and the member
  answers syntactic with a warning, never hanging a build or a question. On Windows a file created
  or deleted since the last pass has the host read the project again in a new compiler process
  (7.0.2 there does not follow such a file it is told of).
- **Two typeorm files' exact TypeScript facts were marked partial** by 46 errors tsc does not
  report: binding a JSDoc link the check never resolves made the compiler record one. A file's
  errors are now the check's.

**Known gaps.**
- **TypeScript 7.0's API is marked unstable.** A 7.x release that changes it can fail a member's
  exact pass with the host's error until jk follows; the member then answers at the syntactic tier.
- **The first exact TypeScript answer on a large project is still slower than tsserver's.** On
  typeorm (3,294 files, its own TypeScript 6.0.3) it takes 5.8 s (12.2 s in 0.72.0) and the
  TypeScript host holds 1.0 GiB after it and 0.63 GiB at rest (1.3-1.5 GiB in 0.72.0), against
  tsserver's 2.4 s to its first references and 690 MiB. After an edit the build takes 5.1 s (most of
  it the type-check) and the exact answer after it 0.79 s (2.3 s), where tsserver's warm answer
  takes milliseconds (`e2e/BENCH.md`).

## 0.72.0

**Upgrading from 0.71.1.** `jk self update` installs this release, or run the installer again (`curl
-fsSL https://jumpkick.build/install.sh | sh`, or `irm https://jumpkick.build/install.ps1 | iex` on
Windows); with Homebrew or Scoop, `brew upgrade jk` or `scoop update jk` once the tap and the bucket
have 0.72.0. Before 1.0 jk keeps nothing of its earlier versions (`AGENTS.md`), so, after it:
- jk is one executable (below, "Changed"). Neither the update nor the installer removes the old
  ones: with an installed daemon service, run `jk daemon uninstall-service` first; delete `jkd` and
  `jk-gocacheprog` (`jkd.exe`, `jk-gocacheprog.exe`) from `~/.jk/bin`; then `jk daemon
  install-service` again. A script that ran `jkd` runs `jk daemon run`, or `jk daemon start` to
  start one in the background. `JK_DAEMON_EXE` is gone.
- Delete `~/.jk/graph` and `~/.jk/cache`, and each project's `target/`: the graph's fragment and
  state formats changed, and a compile's graph facts moved out of its cache record and out of
  `target/`. Old graphs, records and copies are not read.
- On Windows, run `jk daemon stop` from an elevated terminal and from a plain one, then delete
  `%USERPROFILE%\.jk\daemon`: a daemon that ran elevated left files there that Administrators own,
  and this jk refuses daemon files you do not own (or delete the whole `.jk`). A 0.71.1 daemon could
  leave a Go module's compiles running after it stopped: if a delete says a file is "being used by
  another process", wait for them to end. From this release nothing a daemon started outlives its
  stop (below, "Fixed").
- A `jk.toml` with a key `[java]`, `[java.test]` or `[workspace.java]` does not take now fails to
  read, at its line (below, "Changed"). Fix or delete such a key.
- An out-of-tree pack is refused until it is rebuilt: the pack contract is `pack/3`, and `packsdk`'s
  `Trim` is `Trim(ctx, params)`. A client of the daemon's contract reads `daemon/progress`, which
  replaces `daemon/note`.
- Expect one slower run of each kind: Node installs are keyed anew and run once, and the code graph
  reads Go, Java, TypeScript, JavaScript, YAML and properties files again once.

**Added.**
- **TypeScript and JavaScript projects build with no `jk.toml`**, through their own package manager
  (`docs/design/typescript.md`). A workspace (`workspaces` in `package.json`, `pnpm-workspace.yaml`)
  makes each package a member, installed once at the root and built in dependency order. npm, pnpm,
  Yarn 1, Yarn 2+ and Bun run their frozen install, found on `PATH` (or `yarnPath`, or corepack when
  `packageManager` pins one); a missing one is refused with how to get it. `tsc` errors are located
  diagnostics, a `typecheck` script is its own step, Jest's results join Vitest's and `node
  --test`'s, `jk test -S` reaches the runner, and after a passing run Vitest and Jest run only the
  tests related to the files changed since, and say so. A no-op takes 0.02 s against npm's 0.54 s. A
  second checkout of a project jk already installed (a worktree, a fresh clone) gets `node_modules`
  from jk's cache instead of running `npm ci`: the tree is stored file by file with its links and,
  on Windows, its junctions, and laid down copied or cloned, never hard-linked, so an edit in place
  never reaches the cache. A TypeScript package's whole build in a fresh checkout takes 0.05 s
  against npm's warm `npm ci` at 0.42 s; the cold build that stores the tree takes 0.17 s more. A
  tree whose `node_modules/.package-lock.json` is current is kept as it is. The install is keyed
  also on `~/.npmrc` (or `npm_config_userconfig`), `npm_config_*`, `NODE_ENV` and the platform's C
  library. A project with an install script of its own (`preinstall`, `install`, `postinstall`,
  `prepare`) or a workspace package with `bin` still runs `npm ci`.
- **A warm TypeScript type-check.** A `typecheck` script that is `tsc --noEmit` (with or without
  `-p`) runs on a Node process jk keeps warm per workspace, on the project's own Node and
  TypeScript: after an edit only what the edit can affect is checked again (in ky, 0.07 s against
  0.61 s for `tsc --incremental`), and its errors are located diagnostics as before. jk starts it on
  the first check, trims it after each, and stops it after ten minutes idle
  (`JK_PACK_HOST_IDLE_MS`); a check whose process ran out of heap runs again on twice the heap, with
  a warning, on macOS as on Linux (a signal has one name on every Unix: macOS's "abort trap" is the
  `aborted` a pack's out-of-memory rule names). TypeScript 7.0, which has no JavaScript API, runs
  its `tsc` once per check. A worker of any pack that dies of anything but memory now runs its
  execution again once on a fresh one, with a warning where the step failed.
- **Exact TypeScript and JavaScript answers, and a proven rename.** After a build, `jk code`, `-O
  jsonl` and MCP answer from the compiler: the workspace's TypeScript host (the one that runs its
  type-check) reads the project with its own TypeScript 6 or earlier, so `jk code usages total`
  lists the calls through a namespace import, a default import and a re-export under another name as
  verified, and leaves out a local that shadows the name and a string key. JavaScript the compiler
  checks (`checkJs`, `// @ts-check`) answers as TypeScript; in other JavaScript a property access is
  matched by name, and the answer says so. `jk code rename` and MCP `rename` work on TypeScript and
  JavaScript: the edits come from those facts, through re-exports, namespace imports and JavaScript
  importers, and are kept only once the host's type-check of the edited tree passes (with no
  type-check step, once the compiler reports no new problem in an edited file). In every language a
  use the compiler did not bind (a string key, a dynamic call) is now listed for `--also`, never
  edited. The graph no longer reads `node_modules`.
- **Routes are anchors across Go, Java and TypeScript.** A server's routes and its clients' requests
  are read by syntax, so `jk code usages route:GET /api/orders/{id}` lists the Go or Java handler
  and the TypeScript, Go and Java calls to it, and after a rename of the route the next passing
  build lists the calls still on the old path. Servers: Go's net/http, gorilla/mux, chi, gin, echo
  and fiber; Express, Koa, Fastify, Hono, hapi and others, Nest controllers and Next.js route files;
  Spring MVC and WebFlux controllers (the class's `@RequestMapping` joined to the method's), JAX-RS
  and Jakarta REST resources, Micronaut controllers, and Helidon SE, Javalin, Vert.x Web and Spring
  functional routers, with or without the Java pack. Clients: `fetch`, axios, ky and Angular's
  HttpClient; Go's net/http and resty; `java.net.http`, RestTemplate, WebClient, RestClient, Feign,
  Spring's HTTP interfaces, Micronaut's `@Client` and MicroProfile's rest clients. A prefix applied
  in another file is read: Express, Koa and Hono mounting an imported router (`app.use("/api",
  orders)`), Fastify's `register(plugin, { prefix })`, Nest's `setGlobalPrefix`, modules and
  `RouterModule`, chi's `Mount` and `Route`, a gin, echo or chi group passed to another package's
  function, and a Java module's context path in `application.properties` or `application.yml`
  (Spring, Micronaut, Jersey) or its `@ApplicationPath`. A route under a computed prefix keeps its
  own path, inferred. TypeScript and JavaScript also read `process.env["X"]`, `import.meta.env`,
  `Bun.env`, `Deno.env` and a destructured `process.env` as environment anchors.
- **`read` shows a line's anchors.** MCP `read` and `jk code read` (a file, `#line=N,M`, a symbol)
  end with the anchors named on the lines shown and where else each is named (`L12 route:GET
  /api/orders/{} (defined here): web/src/orders.ts:5 (inferred)`), so an agent sees a route's client
  or a variable's definition without asking `usages`. Lines that name no anchor get nothing.
- **The outline tier: the files that are not code.** The code graph reads, as a tier of its own
  below syntactic (`docs/spikes/outline.md`), YAML and JSON (Kubernetes manifests, compose files,
  Helm charts, values and templates, OpenAPI, GitHub Actions and GitLab CI workflows, forge
  templates), container build files, shell, Makefiles, Markdown, protobuf, Terraform/HCL,
  CODEOWNERS, TOML and properties. `jk code outline` and MCP `read` show a manifest's containers,
  images, ports and environment names, and a workflow's jobs, steps and commands. Container images,
  ports, services and CI jobs are anchors (`jk code usages image:ghcr.io/acme/shop`, `port:8080`,
  `job:build`). A Go `os.Getenv("NAME")` or a `process.env.NAME` is a use of `env:NAME`, so a
  renamed variable's stale uses include the code that reads it. The graph now looks in `.github` and
  `.gitlab`. Every answer counts, by why, the text files it did not search (no extractor reads them,
  they are over the size bound, or only the outline tier read them for a question about uses), and
  the outline, anchors or read of such a file says it was not read.
- **Maven and Gradle builds as they are.** A Maven or Gradle project with no `jk.toml` builds and
  tests through `jk build` and `jk test`, with its wrapper or the installed tool, on the JDK it asks
  for (`docs/design/native-builds.md`). An unchanged tree is up to date in milliseconds (0.01 s for
  Gradle), the JUnit reports are jk's results, `jk test -S Class#case` or `-S <module or project>`
  runs the tool's own selection, and compile errors are located. Maven runs one `mvn package` per
  reactor, tests included; a POM that names an outside SNAPSHOT or a Git-reading plugin always runs
  Maven. Gradle runs one invocation, always `--console=plain --no-scan`, its daemon left to Gradle;
  a build that can publish a build scan is refused unless `JK_GRADLE_BUILD_SCAN=1`. Android, `jk
  run` and the other verbs are refused. A directory with both Maven and Gradle files builds with the
  tool whose wrapper is there; with both wrappers or neither, jk refuses and says how to choose.
- **Code graphs of many workspaces under one memory budget**, no longer at most two. Graphs stay
  loaded while they fit, the least recently used are unloaded to make room, and several workspaces'
  large refreshes take turns under the budget, the one asked about first, so a build across
  worktrees no longer stacks their refreshes past the machine. In the `[daemon]` table of
  `<home>/config.toml`, or with the variable, which wins: `graph-memory` (`JK_GRAPH_MEMORY`: a size,
  a share such as `"25%"`, or `"off"`; default half the daemon's memory limit), `graph-ttl`
  (`JK_GRAPH_TTL`, default 2 minutes; a refresh that changed a graph now counts as a use) and
  `graph-max-loaded` (`JK_GRAPH_MAX_LOADED`, unset by default; `0` keeps none between requests). `jk
  daemon status`, `-O jsonl` and MCP status show each loaded graph's memory, and an answer that
  waited for its turn says how long.
- **A new daemon plans from the last one's work.** A daemon that starts after another (an idle-out,
  `jk daemon stop`, a crash) plans from the plan cache, file digests and toolchain bindings the last
  one kept under `<home>/cache/plan` and `<home>/cache/digests`: a no-op on a new daemon starts no
  pack host (a three-member Java fixture: 24 ms against 526 ms, the daemon's start included). jkd's
  peak during a build of jk's own Java tree is 84–87 MiB, against 80–82 before.

**Changed.**
- **jk is one executable.** The daemon is `jk daemon run` (what a client spawns and a service runs,
  in the foreground; `jk daemon start` starts one), and the Go cache helper is `jk gocacheprog`.
  `jkd` (with `--foreground` and its detached mode), `jk-gocacheprog` and `JK_DAEMON_EXE` are gone.
- **On Windows the daemon has the rights of the jk that starts it.** An elevated jk (an elevated
  terminal, an administrator's ssh login, a CI runner) starts and uses an elevated daemon, an
  unelevated jk an unelevated one, each with its own files in `<home>/daemon` (`jkd-elevated.*`
  beside `jkd.*`); neither serves the other's clients. `jk daemon status`, `start` and `stop` act on
  the caller's daemon and say when the other runs; an installed service's daemon is the unelevated
  one; `jk cache nuke` refuses while the other runs; the two daemons' jobs on one workspace wait for
  each other. An npm workspace now builds from an elevated ssh login (its daemon followed none of
  npm's junctions). `jk selective` and MCP `affected_tests` in a repository an elevated terminal
  made, which git refuses to an unelevated jk's daemon, say so with the `icacls /setowner` that
  makes it the user's, not "no git repository".
- **Output by audience, for every verb.** A person sees errors, warnings, notices and a verb's
  result notes; info diagnostics (the test runtime chosen, classes kept apart as an earlier run
  found) and operational notes (`wrote jk-lock.toml` on a build, memory waits, downloads) show only
  under `-v`, and an info or notice is no longer painted as a yellow warning. A failed run still
  names the registry that rate-limited the machine. `-O jsonl`, the details transcript and MCP keep
  every fact, and `jk-results.md` gains a Notes section. A verb's notes are one `  note:` line
  within 78 columns, which `-q` drops; a warning stays under `-q`, and `jk import`'s issues are now
  warnings. Under `-O jsonl` stdout holds only JSON records and stderr nothing: a failure (a usage
  error too) is an `error` record, a warning a `warning`, a hint a `hint`, a diagnostic a
  `diagnostic`, any other line a `message`. A passing tool's output (npm's, Maven's) no longer
  prints on a pipe. `jk build` no longer warns "built without image" or "built without native", and
  what only the tests miss (`node`, `build.test-plugin-jars`) is said only when tests run. A member
  no pack claims is a `core:unclaimed` warning. A test class that passed only when run apart from
  the suite's other test JVMs is now a warning (`java:test-run-apart`): the suite shares state its
  author should fix. Copy is shorter: `jk agents` and `jk new` name the agents they wired on one
  line (the files under `-v`); a complete `jk code` answer's "Complete: …" line shows under `-v` (an
  incomplete one always); `jk test`'s settle line says "Tests passed, served from cache"; `jk
  selective` outside git says to name the files with `--files`; `jk selective --tests` with no
  affected test says so on its chip; the plan phase says "1 action". Downloads outside a build (the
  Java pack's first use, a pack host's JDK, `jk pack install`, `jk self update`, `jk toolchain
  install`) show one progress row with a bar and the terminal's progress (OSC 9;4) that settles to
  one `✓ Download` line; plain output prints a `jk:` line when one starts and when it ends, `-q` and
  agents see none, and `-O jsonl` gets a `download` record.
- **jkd does graph work only for a workspace that uses the graph**: one where a graph question (`jk
  code`, the graph methods and MCP tools), a refactoring or an agent's MCP session used it in the
  last 14 days. Only then does a passing build refresh the graph and name what an edit left stale;
  any other build, on CI or off it, does no graph work, and its `jk-results.md` says "Stale anchors
  not checked" and what starts a graph. `jk code status` shows whether the workspace is active and
  until when. A graph unused for 14 days, or whose project directory is gone, is deleted by the next
  cache cleanup.
- **A compile's graph facts are kept in a cache record of their own** beside the compile's: the
  compile's record, a cache hit and a remote cache's download carry none, and the copies under
  `target/` (the report and the compile state's `graph-facts.jsonl`) are gone. The graph reads the
  facts from a remote cache only to answer a question or for a workspace that already has a graph.
  The cache's daily cleanup no longer deletes the graph's stored pieces, and a large facts record is
  never cleaned as "heavy" after 12 hours.
- **One pack host per pack serves every workspace of the daemon** (per pack, directory, toolchain
  home and launch): at jk-examples' root a build starts one Java host where it started 140, the
  build after it takes 0.2 s where it took 1.6 s, and the first build peaks lower (4.6–6.2 GiB
  against 5.8–6.3). The one host stays warm at rest (about 450 MiB, where two planning hosts held
  200). A host that dies mid-plan is planned on again once. At a group root the build right after
  the first takes 1.7 s, no longer 4.5 s: refreshing `AGENTS.md` and `project/info` start no pack
  host for what the workspace and the plan cache already know, and only the job that downloads a
  pack host's runtime says "downloading".
- **The Java pack host gives its idle Error Prone and processor loaders back as soon as memory is
  wanted**, not only 25 s after a build: when a test run's JVMs are short of the budget, when a
  waiting lease needs the room the busy host holds, and under memory pressure. On a roomy budget
  nothing changes; at `JK_MEMORY_BUDGET=4g` guava's test-again peak is 440–447 MiB against 478–558,
  and its next edit-and-test 0.3 s slower.
- **A key the Java pack's tables do not take is an error.** Any unknown key of `[java]`,
  `[java.test]` or `[workspace.java]`, scalar, array or table, fails at its line, naming the table,
  the nearest key it takes and the keys it takes, for a person and as a located diagnostic in `-O
  jsonl`; a misspelt scalar (`gruop`, `jdk-vendor`, `catalog`) was dropped in silence. A key an
  earlier release read (`[application] java-opts`, `[build] test-workers`, `jdk = "temurin-25"`)
  meets the same error and no longer names the release that dropped it.
- **A comment edit in a Gradle build tested through `jk test` costs what Gradle alone does**
  (0.39–0.40 s against 0.38–0.47 s; it took 0.94–1.00 s): jkd no longer clears
  `build/test-results/test` before the run, so Gradle keeps its test tasks up to date, and their
  results are reported as replayed from when Gradle wrote them. A report an earlier run left behind
  (a compile error kept the tests from running) is removed and never reported as the run's; `jk test
  --rerun` still runs every test.
- **jkd idles out after ten minutes** with no client, job, HTTP request, pack host or worker running
  and no graph in memory (it was three hours after its last client or job). `--idle-timeout` still
  sets it, and a service's daemon still never idles out.
- **Smaller things.** A toolchain install of 16 files or fewer is made durable file by file (about
  40 ms) rather than by flushing the whole filesystem (30 to 580 ms on a busy machine), and a caller
  waiting for another's install of the same toolchain takes over the moment it is done. Finding the
  workspace from a directory stats the few names it asks about in each ancestor instead of listing
  it (under a 15,000-entry `/var/tmp`, 16 ms → 0.04 ms). jkd's log ends the `AGENTS.md` refresh
  after each build job with one `AGENTS.md refresh ended` line.
- **For pack authors.** The pack contract is `pack/3`: every request about a workspace names its
  `root`. `worker/trim` carries `memoryWanted`, which `packsdk`'s `Trim(ctx, params)` receives. A
  test report's `kept` field marks results the tool kept from an earlier run. A store mode,
  `marked`, stores a tree file by file with its links, for any pack. A pack may answer its exact
  graph tier on a worker pool (`graph.worker`, `worker/extract`). jkd forgets the per-workspace
  memory it learned for hosts and workers and learns it again.

**Fixed.**
- **A file's facts were lost on a loaded machine.** A file's syntactic parse is limited by its own
  CPU time, no longer by wall time: with a build running beside the graph's refresh a small file's
  parse could run past its 300 ms and lose every fact of the file, so `jk code usages route:*`
  listed two routes of four and a route the file defines was "not found", with nothing said. A parse
  the limit still stops (a pathological file) is named in every answer's note (`a parse stopped at
  its limit in 1 file (…)`), in text, `-O jsonl` and MCP.
- **On Windows a batch file lost arguments or ran part of one as a command.** With the launcher
  under a path with spaces (a Node under `C:\Program Files`) an argument with a space never arrived
  (`jk test -S "the page is short"` failed), and an argument holding `&` or `|` (a test name, a file
  name) ran what followed as a command of its own. jk now runs a `.cmd` or `.bat` (a package
  manager's launcher, `gradlew.bat`, `mvnw.cmd`, your own script) as `cmd.exe /d /e:on /v:off /s /c
  "..."` with each argument quoted and its `%` defused, and refuses, naming it, an argument with a
  line break, which no batch file can be given. npm and corepack from the bound Node run as
  `node.exe` with their scripts, so a global npm under `%APPDATA%\npm` no longer stands in for the
  bound Node's.
- **On Windows a jk waiting for the jkd it just started could fail with "transport: Access is
  denied."**, or take the daemon for an elevated one, when it connected while a daemon started or
  stopped. A daemon file being deleted at that moment is waited out, its owner is checked on the
  handle it is read through, and a connection the daemon resets as it closes counts as no daemon. A
  jkd starting while a client reads its old token or endpoint no longer fails to replace them.
- **A jk home too long for its daemon's socket broke jk** ("connect: invalid argument") on a machine
  with a long temp directory and no `$XDG_RUNTIME_DIR` (a container, a CI runner). The socket goes
  in `jk-<uid>` under the first of `$XDG_RUNTIME_DIR`, the temp directory and `/tmp` where its path
  fits the OS limit (107 bytes on Linux, 103 on macOS). When nothing fits, or that directory is
  someone else's or open to others, the error names the path, the limit and the remedy.
- **A Kotlin, Groovy, KSP or Scala compile failed with `ClassNotFoundException`** (Scala's
  `xsbt.CompilerInterface`) when the compiler's jars left jk's store (the store's collector, an
  `rm`) after a daemon planned it. The Java pack's plan names the compiler's jars, and a Kotlin
  compiler plugin's, as read with the content it keyed the compile by, so a new daemon plans again
  instead of handing a worker jars no longer there, and the pack host resolves a remembered closure
  again once one of its jars is gone.
- **A worker stopped on purpose failed the run on a busy machine.** A Java test JVM the idle
  watchdog kills, or a compiler whose answers nobody reads any more, is reported by its exit every
  time, not as "plugin pipe closed (worker exit 137): Stream closed"; a compiler frame handler's own
  exception is no longer hidden the same way.
- **A cancelled build stopped a shared worker that had been offered one slot.** A pool that runs
  several executions at once (the TypeScript host, the Java compilers and test drivers) is now sent
  `$/cancel` and kept warm however many slots memory let it have; a worker offered one (on a busy
  16 GiB Mac the TypeScript host was offered one of its four) was killed by the cancel, and the next
  check started a cold one.
- **On Windows a stopped jkd could leave processes running in your tree.** A go command the graph's
  background listing ran was killed at the stop without its compiles, which kept working in the Go
  module's directory, so deleting the checkout or a temporary tree right after `jk daemon stop`
  failed with "being used by another process". jkd is now in a job object of its own that every
  process it starts joins, and a stop ends what is left in it and waits for it.
- **A Java test JVM still loading JUnit was taken for hung.** `[java.test] idle-timeout` counts from
  when the runner starts the first test or container, not from the JVM's start (the JVM has the
  longer of the window and 60 s to get there), so a short window no longer cuts a slow-booting JVM
  on a loaded machine.
- **A Java test JVM out of Metaspace ran on until something else stopped the build.** Its runner
  could no longer define the class its own report of the error needed and died without exiting the
  JVM, a thread the tests left behind kept the JVM up, and the hang watch counted the warning JFR
  then printed every second as a sign of life, so `[java.test] idle-timeout` never took it for hung.
  The JVM now ends at once and the step fails saying so; HotSpot's own log lines no longer count as
  a test JVM's progress.
- **A Java test JVM that ran out of heap failed the run** when closing its command channel failed of
  the same heap ("Self-suppression not permitted"). It is run again on a larger heap.
- **`jk-results.md` could be read half-written.** Its stale-anchor section is written with it before
  `jk build` returns, never appended a moment later (an agent reading it at once missed it; `jk
  clean` straight after a build met the open file on Windows). A graph-active workspace's check,
  which needs a refresh after the build, ends in `target/jk-anchors.md`, which the results name and
  `jk results` prints.
- **A cancelled job did not say who cancelled it.** Its outcome carries the cause (`job/cancel`, its
  client going away, the daemon's forced stop), and the agent report's headline names it (`CANCELLED
  build app · 87ms — the daemon was stopped`). A step the cancel stopped reads `cancelled after
  47ms`, not `failed`. A refactoring whose check build was cancelled says so, and that nothing says
  the edits are wrong, where it said "after the edits the build failed".
- **A Maven import waited on a stalled parent or BOM read** until the repository or the request's
  timeout gave up. The request is cancelled at the stall window (`JK_RESOLVE_TIMEOUT_MS`), the
  import ends naming the URL, and an abandoned request is not asked again.
- **The Go graph's exact pass skipped a file that needs both a custom build tag and another
  platform** (`//go:build bench && !linux` on Linux), so an answer over the whole module was "mixed"
  and never complete. Its tag pass runs on the first platform that builds it.
- **On Windows the cache cleanup could leave a deleted graph's state behind for good** when an open
  file interrupted it; it finishes the deletion at its next run. A graph whose project directory it
  cannot read, for another reason than its absence, is kept and named in jkd's log.

**Known gaps.**
- **The first exact TypeScript answer on a large project is slow, and its host is large.** On
  typeorm (3,294 files) the first exact answer takes 12.1 s and the TypeScript host holds 1.46 GiB,
  against tsserver's 2.4 s to its first references and 690 MiB. After an edit the build takes 4.9 s
  (4.1 s of it the type-check) and the exact answer after it 2.3 s, where tsserver's warm answer
  takes milliseconds (`e2e/BENCH.md`).
- **TypeScript 7.0 stays at the syntactic tier**, with a warning: it has no JavaScript API for the
  host to read.
- **The first index of a large Java tree peaks higher.** With route anchors jkd's peak during the
  first index of the Java-only jk's tree (4,300 Java files) rose from 235 to 263 MiB (means of two
  alternated pairs), and an edit with the linker thawed is 4 % slower (`e2e/BENCH.md`).
- **A wide Java rename is slower than the Java-only jk's.** Renaming `Hashing.sha256Hex(Path)` on
  jk's own Java tree takes 40.6 s, proven by a 12.7 s check build, against 37.0 s for the Java-only
  jk, whose rename is not proven (medians of five alternated rounds on a 20-thread machine,
  `e2e/BENCH.md`).

## 0.71.1

**Upgrading from 0.71.0.** This release cannot be reached by `jk self update` from 0.71.0 or
earlier: its signatures are in another format (below, "Changed"), and 0.71.0 refuses them. Before
1.0 jk keeps nothing of its earlier versions (`AGENTS.md`), so:
- Run the installer again (`curl -fsSL https://jumpkick.build/install.sh | sh`, or `irm
  https://jumpkick.build/install.ps1 | iex` on Windows).
- Delete `~/.jk` first: this jk reads nothing an earlier jk left in its home.
- Run `jk lock` in each project.
- Pin the starter guard packs at 0.71.1 in each project's `jk-guards.toml`
  (`cc.jumpkick.guards:<name>:0.71.1` in `[guards] extends`), then run `jk lock`: a pin at any
  other version is refused.
- Trust each plugin again by its jar's digest: `jk trust plugin sha256:<hex>`. A trust by name or
  group trusts nothing.

**Added.**
- **Verbs at a group root.** At a `jk.toml` with `[workspaces]`, `jk build`, `test`, `format`,
  `install`, `guard`, `lock`, `update`, `clean`, `explain` and the other build verbs run in every
  member, one job each, all at once on jkd's one scheduler under its memory and CPU admission, each
  member's output printed whole in the order `members` lists them, then one total. Members
  are independent: jk reads no order between them. The excluded members are named with their reasons, `-p <root profile>` adds them back,
  `-m` picks members by path or name. `jk run`, `dev`, `watch`, `publish` and `release` are refused
  there. jk-examples' 46 workspaces: 57–86 s from a fresh home with its package caches seeded (174–210 s one at a time), 3.3–3.7 s
  up to date after it (35 s) and 0.2–1.1 s after that (2.5–2.7 s), at twice the peak memory
  (5.8–8.0 GiB: many runtimes alive at once; `JK_MEMORY_BUDGET` narrows it for wall time;
  `e2e/BENCH.md`).

**Fixed.**
- **A Next.js build ran again on the build after the first.** `next build` writes `next-env.d.ts`
  beside the sources, which the node pack counted as an input; it no longer does.
- **A step waiting on memory a busy pack host held waited for the host's ten-minute idle-out.** The
  host asked to exit while it served a request ignored the ask; it now exits as soon as its last
  request ends, and the waiting step runs then.
- **A group root's first build from an empty home never finished.** One workspace's JDK catalog ask
  waited, under the catalog's lock, for its pack host to get memory that the other workspaces'
  hosts held while they waited on that lock. A host now starts before the lock is taken, and a
  host asked to exit while it was starting exits once its first request ends.
- **A group root's build under a small memory budget stopped for good.** With `JK_MEMORY_BUDGET=4g`
  (an 8 GiB machine's default) jk-examples' first root build waited forever: a step's processes
  waited in line behind leases that waited for the host or worker that step held. A lease that a
  held host or worker waits for now goes first, and never waits for room that only the line frees.
- **`jk code query` finds code by the words a person uses again.** It matched a question's words
  only against whole symbol names and walked one hop, so it named the answer for 5 of jk-examples'
  10 agent-graph questions. It now ranks declarations by the words of their names (`WEEKEND_PERCENT`
  has weekend), doc summaries, annotations and paths, weighted by rarity, reads the project's
  `[graph.aliases]`, takes no test source as a seed unless the question is about tests, and walks
  three hops (10 of 10). `jk code read <Type>` no longer prints the type's constructor twice.
- **`jk code query` is as fast as before it learned to rank by words** (on this repository: the first
  question after a restart 2.8–3.2 s → 0.65–0.71 s, the first after an edit 1.6–1.8 s → 0.12–0.37 s,
  later ones 150–280 → 84–103 ms, against 0.62–0.91 s, 0.11–0.19 s and 83–97 ms before; jkd at
  rest 210–227 → 148–158 MiB): the word index is built once per graph, kept beside the snapshot
  (`search-*.bin`, rebuilt when missing or unreadable) and laid over per edit, scoring runs on every
  core, and the answer's walk reads the graph's indices.
- **MCP's `build`, `test` and `publish` at a `[workspaces]` group root refuse, naming the members**
  (and the excluded ones with their reasons) to call them with; they answered "FAIL build" and
  "no run record".
- **A Java build saw no `jk.toml` edit that kept the file's size and put its modification time back**
  (version 1.2.3 → 1.2.4, then `touch -r`) once the file was older than 2 s: the Java pack now stamps
  manifests and locks by change time and inode (Linux, macOS) or by content (Windows).
- **A build with tests failed to plan on Windows when the environment held a variable whose name
  has a space** (`IntelliJ IDEA`, which JetBrains' installer sets): "env ... is not a variable
  name". An action may now key and receive any variable a platform's environment holds; only `=`,
  NUL, a line break or a leading space make a name jk refuses.
- **A jkd started by a client that lost the race to another client's daemon could keep running**,
  and serve the home once the winner stopped. The client now stops and reaps a daemon it started
  that is not the one that answered.
- **A 401 or 403 named no reason when jk had refused the stored login** (other users may read the
  file): it said there was no login. It now names the file and why it was not used.
- **A Java pack JVM launched while memory was short could die of heap and start again.** It was
  sized by the memory free at launch, under what jkd remembered it needs, and a JVM shared by
  several workspaces was remembered only by the one that started it. It now starts at its
  remembered need (still within the pool's budget), and every workspace it served remembers it.
- **The Java pack host held its last compile at rest when the project uses Error Prone** (0.71.0):
  Error Prone's static caches, alive with its warm classes, kept the compile's trees and symbols
  (guava's session: host at rest 874–884 → 398–440 MiB, gson's 501–515 → 436–437 MiB; walls level).
  A compile's caches are now emptied when it hands its processor loader back.
- **A code question with `--no-fresh` right after an edit could find no sites** when the edited
  file's parse stopped early or the edit left a syntax error: the declarations the parse lost took
  the other files' compiler facts with them. They are kept until the file's facts are fresh, and
  a file with a syntax error counts as partially read.
- **A second `jk build` of a Go module with nothing changed went back through go**, and go ran
  again every package whose own check had moved (tests that read the repository root see `.git`
  change under `git status`): 52–69 s on macOS and WSL, 153 s to 8 min on Windows for this repository.
  A test step in which every package passed is now kept whether go ran the tests or answered them
  from its cache, so the second build replays it: 0.14–0.76 s on all five test systems
  (`e2e/BENCH.md`, "A second build with nothing changed").
- **A JDK the client's `JAVA_HOME` alone named could not run the action planned on it**
  ("toolchain:jdk:… is not bound to an install" for xxl-job's javadoc): an action's toolchain now
  resolves with the job's environment, and the install a pack host was started on resolves by its
  name.
- **A Java member's tests ran on a JDK that could not load their class path** (analysis-ik:
  `java = 17`, Lucene built for 21, `UnsupportedClassVersionError`): a jar on the test class path
  built for a newer Java now raises the tests' JDK to its line, and the plan names the jar.
- **The Java pack kept a Maven-repository file's digest across a same-size rewrite with its
  modification time put back**: it stamps the file by change time and inode, or by content on
  Windows.
- **On Windows the Java pack kept a `[java.plugins]` jar's hash across a same-size swap with its
  modification time put back**, the hash trust is checked against: the jar is stamped by content
  there.
- **The build after a fresh home's first asked the Java pack's hosts again** for most of a group
  root's workspaces (7.3–9.1 s at jk-examples' root): the library registry fetched partway through,
  package copies the store hard-linked and the suite records a test run writes each dropped saved
  plans that had not changed. The registry is now an input only of the reads that used it, a
  package copy is held by its digest, and a suite's plan reads only what it plans from: 3.3–3.7 s,
  four workspaces with a real change of their own asked again (`e2e/BENCH.md`).
- **A group's first build from a fresh home could refuse a member's short library name**
  ("unknown library `testng`", 1 in 19 at jk-examples' root): a member read while another
  member's host fetched the library registry found the copy fresh, fetched nothing and gave up.
  A refused read, and `jk deps add`, now look again whenever a copy is on disk.
- **A group's first build could fail a Spring Boot member at planning** with "jk-lock.toml has no
  [[tool]] row for …spring-boot-loader… run jk lock" (2 in 37 at jk-examples' root): two
  workspaces with the same lock wrote the Java pack's copy of it at once, and a plain replace
  removes the file before its rename, so the other host read no lock. It is replaced atomically.
- **A Node member's build and test scripts could run at once in its directory**, and SvelteKit's
  type sync in one deleted `.svelte-kit/types` files the other's `svelte-check` was reading
  ("Cannot find module './$types'", 1 in 37 at jk-examples' root). A member's install, build and
  test now run one at a time; members still run at once.

**Changed.**
- **The installers verify a release with `ssh-keygen`, not OpenSSL.** `LATEST.sig` and
  `SHA256SUMS.sig` are SSH signatures (ed25519, namespace `jk-release`) by the same release key.
  macOS needs nothing from Homebrew, and Windows needs no Git install when the OpenSSH Client
  feature is on. `jk` checks the same signatures itself and refuses a raw ed25519 signature, which
  is why 0.71.0 cannot update to this release.
- **`jk new` and `jk import` write jk's `jk.toml` format directly, and jk ships no manifest rewriter**
  (`packs/java/bin/jk-manifest-rewrite` is gone). A `jk.toml` still in the Java-only jk's flat form
  is refused: run `jk import` again on its `pom.xml` or `build.gradle*`, or move its keys under
  `[java]` by hand (`docs/manifest.md`).
- **The first code question on a Java tree answers sooner.** A graph built on disk builds four
  segments at a time: on jk's own Java tree the first answer 8.2–8.4 → 6.7–6.8 s and everything
  exact 37.5–37.8 → 33.6–34.7 s, jkd's peak level (`e2e/BENCH.md`, four alternated pairs). A new
  graph's warm-up no longer reads the whole mapped base: at most 106 MiB of its file pages for
  20 ms against 139–140 MiB for 170–180 ms.
- **`jk agents` leaves a `Bash(jk *)` rule in a Claude Code settings file alone**: it is the user's
  rule, not one jk removes.
- **The library catalog that ships with the Java pack wins over the fetched registry** for a
  short name both hold; the registry only adds names. A plan that met no unknown name does not
  depend on the registry.

**Removed.** Before 1.0 jk keeps no compatibility with its own earlier versions (`AGENTS.md`).
- **`jk migrate`, and every reader of the Java-only jk's manifests and locks.** Run `jk lock` where
  the lock was written by the Java-only jk.
- **`jk storage --remove-old` and the handling of an earlier jk's home.** Delete `~/.jk`.
- **Starter guard packs pinned at an earlier version are refused.** Pin them at this version in
  `jk-guards.toml`, then run `jk lock`.
- **The earlier client's words:** `jk engine` (use `jk daemon`), `jk inspect` (`jk tasks inspect`),
  `--rebuild` (`--redo`), `jk jdk del` (`jk jdk uninstall`), `jk new --no-module` (`--no-member`),
  and every hidden option alias.
- **The pack contract is `pack/2` and required.** A Java pack built before this is refused.
- **Plugin trust by name or group.** Add each plugin again with `jk trust plugin sha256:<hex>`.
- **A lock of the Java-only jk at a workspace root is no longer read by the Java pack.** With it
  went first-party worker jars for tests and the fat jar's SBOM.
- **"engine" for the daemon.** The HTTP header is `X-Jk-Daemon-Epoch` and its 409 body
  `daemon-epoch-mismatch`; the MCP `skill` tool's topic is `daemon` (no `engine`). Reload open
  dashboard tabs.

**Known gaps.**
- **At a group root the build right after a first build takes 3.3–3.7 s** at jk-examples' root,
  not the 0.2–1.1 s of the builds after it: four workspaces plan again for a change of their own
  and each starts a pack host again.
- **Over MCP a group root runs nothing**: the build, test and publish tools refuse there, naming
  the members to call them with.
- **With Error Prone, the Java pack host holds 10–15 % more at rest than before 0.71.0** for about 25 s
  after a build (guava 398–440 MiB against 340–389, gson 436–437 against 390–399; guava's test run
  after an edit peaks about 300 MiB higher): the warm plugin classes that keep edits fast, given
  back when the host's idle loaders close.

## 0.71.0

**Upgrading from 0.70.2.** `jk self update`; with Homebrew or Scoop, `brew upgrade jk` or `scoop
update jk` once the tap and the bucket have 0.71.0: a release does not push them itself, they follow
by hand after the release is verified, so they can be a little behind `jk self update`. The update
fetches the Java pack's 0.71.0 files if the home used the pack, keeping 0.70.2's for `jk self
rollback`. Projects pinned at an earlier release's starter guard packs keep their pins: `jk guard`
and `jk lock` pass with `jk-guards.toml` untouched, and `jk-lock.toml` too unless it holds rows
keyed by the jk version (a Quarkus project's two tool rows are written again by each release's
`jk lock`); this release's starter packs are 0.70.2's, byte for byte. Two things to know:
- **A Java build that resolves compiles while it downloads** (below, "Changed"). It is on by
  default; a jkd started with `JK_EARLY=0` in its environment does what 0.70.2 did. A build over an
  unchanged lock (every warm and no-op build) is unchanged.
- **Lint stays where 0.70.2 put it.** `[java.lint]`, whether written by hand or by `jk import`,
  runs under `jk guard` and `jk test -g`; `jk build`, `jk test`, `jk install` and `jk publish` do
  not lint unless the table says `run-on = "build"`. Nothing about it changed in this release.

**Fixed.**
- **A job could outlive the jk that started it.** When the client's connection closed, the job's
  cancel could be lost on a loaded machine, and the job ran on with no one watching: a `jk dev`
  session whose client was killed kept its application and sidecars running (0.70.2's known issue).
  A closed connection now cancels every job it submitted and did not detach.
- **`jk dev` said ready when another program held the port.** With the application's port already
  taken, the session reported ready on the other program's answer, and the application then exited
  on "address already in use". Before each start the port is checked; a holder is named with its
  pid and command (`port 8080 is already taken by pid 4242 (node server.js) on 127.0.0.1`) and its
  answers never make the session ready; an application that exits before it is ready is reported
  with its last lines (`docs/user/dev.md`).
- **Tests that plug into the JUnit launcher died.** A test class path that registers a launcher
  service (a `TestExecutionListener` in `META-INF/services` of the test resources, a fixture or a
  sibling jar) failed with `NoClassDefFoundError: org/junit/platform/launcher/TestExecutionListener`:
  the launcher jk adds loaded below the tests. Such tests now load the launcher with them, as
  Surefire and the Java-only jk do.
- **A test JVM's death by memory was misread.** A JVM that ran out of heap without leaving jk's
  mark failed the step instead of being given more heap; a JVM that ran out of Metaspace was given
  more heap up to four times, which cannot help. Each death is now read from HotSpot's report and
  the JVM's own last lines as well: heap is retried with more, and Metaspace, direct buffer memory,
  native threads and an oversized array are named, with what to raise, and not retried.
- **A Node install over an existing `node_modules` was refused** ("a link (or not a directory)")
  whenever the install had to run again: a new jk home, or a changed `package.json` or lock. It now
  runs over it.
- **`jk code rename` was refused** ("has no exact facts") when a Java file outside every source root
  of its member, such as a guard's source, spelled the name. Such a file is matched by name now.
  A rename right after an edit to a Kotlin file of a mixed Java and Kotlin member could also start
  from facts older than the edit; it now waits for that file's compile.
- **The daemon's housekeeping could run twice at once**, and the second pass then no longer stepped
  aside when a build started. One pass runs at a time.
- **A Scala member compiled again with nothing changed.** The Scala compiler's jars, which key every
  compile of a member with Scala sources, were listed in one order when jk resolved them and in
  another when it found them in its store, so a build that resolved them afresh (its store's copy
  gone) after one that found them, or the other way round, compiled each such member again. With
  this release's early compiles it could also happen on the build right after a project's first
  resolve. The jars are listed in one order now.

**Changed.**
- **Early compiles.** On a Java build that resolves online (no `jk-lock.toml` yet, or a `jk.toml`
  the lock no longer matches), a member's main sources compile as soon as its compile class path is
  decided, while the rest of the resolve is still downloading, and the build takes those results
  over under their own keys. A member with declared annotation processors, variants or a build
  plugin waits for the resolve as before; `jk lock`, `--offline`, `jk format` and `jk audit` start
  nothing early. assertj's first build in a fresh home, three alternated pairs: 21.99–24.27 →
  14.52–17.52 s, locks identical. The cost is memory: the Java pack's JVM peaked higher on few CPUs
  (median 663 → 698 MiB) (`e2e/BENCH.md`, "Branch `early-build`").
- **Cold resolves are faster.** Kotlin's and Scala's compilers are fetched as the resolve starts
  instead of at their member's turn, and up to four members' graphs are solved at once (answers,
  diagnostics and lock sections in member order as before). assertj from a fresh home, its
  resolve: 12.6–14.5 → 11.3–11.9 s from the first, a median 11.98 → 11.27 s from the second; locks
  byte-identical (`e2e/BENCH.md`, "Branch `tool-resolve`", "Branch `member-solves`").
- **The Java pack's compiles use less CPU.** javac's plugins (Error Prone, NullAway) load through
  the pooled processor loader instead of a new one per compile, and the pack's JVM runs four JIT
  compiler threads. On jk's own Java tree a cold build 35.6–36.6 → 31.1–31.6 s with 38 % less CPU,
  an ABI edit 10.5 → 8.2–8.5 s. The cost: on 6 CPUs that edit's peak memory rose (median 1,134 →
  1,247 MiB), released when the daemon settles (`e2e/BENCH.md`, "Branch `jit-cpu`", "Branch
  `jit-peaks`").
- **The build scheduler starts the longest chain first and leaves it room.** Among steps ready
  at once, the one with the longest chain of work still behind it (by the times jkd remembers) is
  admitted first, and while a chain far longer than the rest runs, steps off it leave it part of
  the slots. assertj's `jk test`, five alternated pairs: a median 34.99 → 32.64 s with a warm
  store and 33.99 → 32.06 s with a cold one, faster in every pair; jk's own tree, commons-text and
  the edit loops level (`e2e/BENCH.md`, "sched-validate").
- **At most two idle Java pack JVMs across workspaces.** A daemon that built many workspaces in turn
  kept one JVM per workspace until each idled out (ten minutes). It now keeps two idle ones of a
  pack, shutting down the least recently used past that (`JK_PACK_IDLE_HOSTS` in jkd's environment
  sets the number; 0 for no bound). Eight small workspaces built in turn: 8 JVMs (1,532 MiB) → 2–3
  (at most 490 MiB). A workspace whose JVM was shut down starts one again (a no-op build 554 ms
  against 19 ms). `jk daemon status` lists every running pack JVM with its workspace and resident
  memory, and says what holds leased memory past the budget.
- **jkd holds less memory with a code graph.** The graph's mapped files are held to a budget while
  it is worked on, a merge of its segments reads them in order, a new graph is scanned once instead
  of three times, and the linker keeps fewer strings and tables (`e2e/BENCH.md`, branches
  `graph-mem`, `linker-live`, `warm-once`, `seg-merge`). The background compile of test sources
  after a first index starts when the first question ends, without waiting for idle time.
- **Smaller things.** A jar confirmed from the Maven local repository keeps its checksum, so the next
  process does not read its `.sha1` again (the first `jk format --check` after a restart 0.4–1.2 s
  faster on jk's tree); `-O jsonl` with many test cases holds less (jkd's peak 86–92 → 73–74 MiB at
  200,000 cases).

## 0.70.2

**Upgrading from 0.70.1.** `jk self update`. Projects made or migrated by 0.70.0 or 0.70.1 keep
their starter guard pins (`cc.jumpkick.guards:<name>:0.70.1` in `jk-guards.toml`): this release
answers them from a checked record of what each release shipped, and `jk guard` passes with nothing
to edit. The update fetches the Java pack's 0.70.2 files if the home used the pack, keeping 0.70.1's
for `jk self rollback`. Three things to know before you start:
- **Lint moved to `jk guard`.** `jk build` and `jk test` no longer run Checkstyle, PMD, SpotBugs or
  detekt; `jk guard` and `jk test -g` do, and a finding fails the guard, not the build (below).
- **Your lock may change at the next `jk lock`** (or the next build after a `jk.toml` edit): `jk
  lock` now hands the solver what the Java-only jk's lock did (below, "Locks"). A build over an
  unchanged manifest reads the lock and does not move it.
- **If you write a jk plugin:** the plugin SDK POMs published for 0.70.0 and 0.70.1 lost their
  dependency on `cc.jumpkick:jk-host`, so a plugin naming only `jk-plugin-sdk` failed its tests
  with `NoClassDefFoundError: cc/jumpkick/host/Log`. On SDK 0.70.0 or 0.70.1, declare
  `cc.jumpkick:jk-host` at the same version yourself; SDK 0.70.2's POM carries it again.

**Fixed.**
- **Windows: a path naming a network share made jkd connect to that host.** On 0.70.0 and 0.70.1,
  on Windows only, a path argument such as `\\host\share\x` was opened before it was refused (or,
  as the first `dir` of an MCP session, was taken as the workspace), so jkd connected to that host
  over SMB, offering it the user's credentials. It could be reached through an MCP tool's `dir` or
  path arguments, the dashboard's HTTP routes (with its token), and `-C`/`-D` of a jk an agent
  started. A share, a device or a `\\?\` path is now refused before anything opens it, unless
  `[agent] roots` names a root on that same share or `[agent] confine = false`; a drive letter
  mapped to a share works as any drive. If you run agents with jk on Windows, update
  (`SECURITY.md`).
- **`jk lock` after an update broke `jk guard`.** On 0.70.1 a project pinned at an earlier release's
  starter guard pack lost the pack's row at `jk lock` ("is not in any repository the project
  reads"), and `jk guard` then refused the project, asking for `jk lock` again. `jk lock` now keeps
  a guard pin whose jar the store holds; a guard pack that cannot be pinned is an error naming it
  and where it was looked for, and the lock is left as it was. A lock that would differ only in its
  `generated-by` line is left alone, so `jk lock` after `jk self update` is no diff.
- **The plugin SDK's POM** keeps its compile dependency on `jk-host` (above); the release build
  refuses a POM without it or with a coordinate declared twice.
- **Quarkus' conditional dependencies were never locked.** `quarkus-rest-kotlin` (with
  `quarkus-rest` and `quarkus-kotlin`) and `quarkus-vertx-kotlin` were neither locked nor shipped,
  so a Kotlin Quarkus application failed to start (`ApplicationCoroutineScope`). A lock an earlier
  release wrote gains the rows at the next build.
- **What `jk lock` hands the solver.** `[java.resolve]` policies were not honoured (`platform =
  "floor"`, `unmapped = "strict"`, and `pom-repositories = "ignore"`, which let a POM's own
  repository serve a package); a workspace root's `[java.repositories]` and `[java.resolve]` did not
  reach its members; with a BOM managing the Kotlin family (Spring Boot's), `kotlin-reflect` and its
  kin took the BOM's version instead of the compiler's; a `kotlin` below the floor or given as two
  parts (`"2.4"`) was not raised to the floor; `jk update` could move a version down from the lock
  it replaced. Each now locks as the Java-only jk 0.60 did (`e2e/BENCH.md`, "What jk lock hands its
  solver").
- **A job's `build.packs` over HTTP** took any key: the Go pack's `testFlags` could write a coverage
  profile outside every workspace. A key is now taken only when its pack declares it; anything else
  is a 400 naming the key (`SECURITY.md`).
- **The dashboard's routes stay in the workspaces jkd serves.** On 0.70.1 a holder of the HTTP
  token could read another project, run a sibling's tests, have the audit write its VEX file anywhere
  and cancel every job. Every path an HTTP route takes must now lie in a workspace the daemon opened
  or keeps runs of, or in `[agent] roots`; anything else is a 403. An HTTP request's
  `build.audit.source` is dropped, like its `env` (`SECURITY.md`).
- **A member did not take the workspace root's profiles and suites.** `jk test -p ci` was refused in
  a member that declared no profile of its own. A member now takes the root's profiles, test suites,
  `[publish]`, image registry facts and `[env] scope` by the Java-only jk's rules
  (`docs/user/java/migrating.md`, "What a member takes from the workspace root").
- **Build-logic scripts added or removed did not replan.** A script added, removed, edited or made
  executable in a member's or the root's `.jk/scripts` (or a `[java.build] logic` directory) ran
  from, or failed on, a stale cached plan. Each now replans.
- **A plugin's provided jars reached javac only.** kotlinc, groovyc and KSP now compile against them
  too (an IntelliJ Platform plugin written in Kotlin or Groovy failed with unresolved references),
  and a changed provided jar compiles the Kotlin or Groovy again.
- **Three messages said what is not so.** `jk code query`'s hint named `jk graph neighbors`, which
  this jk does not have; it names `jk code usages <Type.method>` now, and a test holds every hint, MCP
  text, the guide `jk agents` writes and `docs/user` to the command table. `[java.deny]` made `jk
  build`, `jk guard` and `jk publish` warn "built without deny": the policy is checked by `jk deny`,
  as under the Java-only jk, never by a build, and the warning is gone. A Quarkus build told you to
  add `com.aayushatharva.brotli4j:native-linux-x86_64` to `[dependencies]`, which would pin a Linux
  jar on every platform; it now says the artifact is optional and platform-specific, that the
  application goes without Brotli HTTP compression, and not to add it.

**Changed.**
- **Lint runs under `jk guard`, not `jk build`.** `[java.lint]` (Checkstyle, PMD, SpotBugs, detekt)
  runs under `jk guard` and `jk test -g`, cached like any step. `jk build`, `jk test`, `jk install`
  and `jk publish` do not lint. `[java.lint] run-on = "build"` puts the tools back in every verb that
  builds the jar, under the same cache keys (`docs/user/java/migrating.md`, "Lint runs under `jk
  guard`").
- **`jk build -S` does not compile test sources.** Unchanged behaviour, now documented: a change that
  breaks test code shows at the next `jk test` or plain `jk build`.
- **Locks.** At the next `jk lock` (or build after a `jk.toml` edit), a lock written by 0.70.0 or
  0.70.1 may change: the `kotlin` or `scala` field is recorded where the language is declared; a
  Kotlin family a BOM manages moves to the compiler's version (`kotlin-reflect` 1.9.25 to 2.4.21
  under Spring Boot 3.5); a `kotlin` below the floor or in two parts moves the standard library to
  the floor (2.4.10); a member declaring `[java.resolve]` gets its policy's versions, or the conflict
  it asks for; a workspace member gains the root's repositories and `[java.resolve]`; a Quarkus
  project gains its conditional dependencies. On jk-examples' kotlin-cli, the lock `jk migrate`
  wrote gained one line per member, `kotlin = "2.4.21"`, and nothing moved.
- **An HTTP request cannot add a workspace.** Your jk (any command in the workspace) or an agent's
  session opens one; a dashboard or API request naming another directory is refused.
  `[agent] confine = false` lifts this.
- **A guard pack that cannot be pinned is an error**, naming the pack and where it was looked for,
  instead of a warning and a dropped row.
- **Templates ship in the Java pack.** Every template `jk new` offers is in the pack, versioned with
  the release and available offline. The clone of `JumpKickOSS/jk-templates` on first use is retired
  (`[templates] official` defaults to none; a configured catalogue and `[templates.sources]` still
  work), and a clone an earlier release left in the store is not listed.
- **Guard results and suites that start a program are cached.** A repeat `jk guard` or `jk test -g`
  with nothing changed runs no guard worker (on jk-examples' hotel-reservations, `jk test -g` 0.08 s
  against 0.27-0.31 s). A suite whose tests start a program is keyed on that program's file and on
  the whole environment, instead of never being cached; a program named by a relative path stays
  uncached, with a note.
- **`jk migrate --dry-run` previews the lock.** It runs the migration on a scratch copy under the jk
  home and prints the lock report (rows kept, moved, added, left out; members refused) as the real
  run would, writing nothing in the workspace. It therefore starts the daemon and may download
  packages. It also prints the rewriters' notes, and the old lock's `[jdk]` is named with the
  `jk toolchain` pin that keeps it.
- **`jk storage --remove-old`.** `jk storage` lists what jk 0.60 left in the home (`lib/jk-engine`,
  `cache/sha256`, `cache/actions.jk-0.60`) with sizes and an old engine still running from it;
  `--remove-old` stops that engine and removes them (at a terminal, `jk storage` asks).

**Known.**
- **A `jk dev` session whose client is killed can leave its processes running.** Seen once in CI:
  the application and its sidecars were alive a minute after the client went away. Not reproduced
  in 60 local tries under load; 0.70.0 and 0.70.1 very likely have it too. This release logs what
  is needed to find it. If it happens, the processes have to be ended by hand.

## 0.70.1

**Upgrading from 0.70.0.** `jk self update`. A project that jk 0.70.0 made (`jk new`) or migrated
pins its starter guard packs at 0.70.0 (`cc.jumpkick.guards:<name>:0.70.0` in `jk-guards.toml`),
which were published only inside 0.70.0's Java pack; this release ships the same rules and answers
those pins with them, digest for digest, so `jk guard` passes with nothing to edit (without that,
it refused them as "not in any repository the project reads"). The update fetches the Java pack's
0.70.1 files if the home used the pack, keeping 0.70.0's for `jk self rollback`. The first Java
build after it compiles and tests again: the Java pack's action keys name its version.

**Fixed.**
- **A Go module whose `go` line is older than 1.24 failed to build when no newer Go was installed.**
  jk downloaded the line's last patch (Go 1.23.12 for `go 1.23`) and its build step stopped with
  `flag provided but not defined: -json` (`go build -json` is new in Go 1.24). A `go` line is a
  minimum, so jk now downloads a current Go (the line's newest patch while the Go project still
  supports the line, else the newest stable release) and never binds a Go older than 1.24, the
  oldest its Go harness drives. A local Go that satisfies the line but is older than 1.24 is passed
  over for a download; offline, or with an exact `[go] version` below 1.24, jk refuses before
  running anything and says what it needs (`docs/user/workbench.md`, "Which Go builds a module").
- **`jk lock` said "up to date" over a lock missing a pin `jk build` needs, and the build sent the
  user back to `jk lock`.** A lock whose `[[plugin]]` row for a Kotlin compiler plugin (or a
  compiler's closure, a jar of it, a step's tool such as protoc, a guard pack, a third-party
  plugin, an annotation processor's row) had been deleted, or that a pre-release jk wrote without
  it, passed `jk lock` and `jk lock -F` untouched, because the lock is checked against the
  manifests only; `jk build` then failed with "not pinned by digest … run `jk lock`". `jk lock` now
  always completes the lock, keeping every version and digest it holds and adding each missing pin,
  and `jk lock -F` asks the harness again instead of a remembered answer.
- **`jk import settings.gradle.kts` (or `settings.gradle`) was refused** with "no pack imports
  settings.gradle.kts". The Java-only jk imported a multi-project Gradle build from its settings
  file; jk imports it again, the same as from the build script beside it, and a directory with
  only a settings file is found without naming it.
- **An Android project locked by jk 0.60 or earlier sent the user round after `jk migrate`**: the
  old lock was kept, so `jk build` said to run `jk migrate`, `jk migrate` said to run `jk lock`,
  and `jk lock` refused Android. When every member of a workspace is refused (Android is not built
  by this release), converting the old lock now replaces it with this jk's, which pins nothing of
  theirs (version control keeps the old one), and every verb gives the refusal. A failure to
  resolve (offline, a conflict) still keeps the old lock.
- **`jk gradle` and `jk mvn` wrote the account's `~/.gradle` and `~/.m2` under a private `HOME`**:
  a JVM takes its home from the account, not from `HOME`. They now run with
  `GRADLE_USER_HOME=$HOME/.gradle` and Maven's `user.home` set to `$HOME` (`MAVEN_OPTS`), unless
  you set `GRADLE_USER_HOME` or `MAVEN_OPTS` yourself; with an ordinary `HOME` nothing changes. The
  Gradle and Maven builds of a source dependency follow the same home.
- **A Go package added in a directory that held no Go file was missed until the engine
  restarted.** The first Go file written in an existing directory without one (a `tools/` or
  `docs/` folder, a test's output directory, at any depth) moves only that directory, which the
  engine's remembered `go list` answer did not watch: `jk test -S` of the new package answered "No
  tests to run", `jk build` did not install a new command there, and `jk run` could not start it.
  A plain `jk test` or `jk build` still ran the new package's tests, since go test lists the
  module itself. The engine now watches every directory of the module that Go looks in, and
  checks again a directory changed within the file system's timestamp step of being stamped.

## 0.70.0

The first release of the Go JumpKick: the client `jk`, the daemon `jkd` and the `GOCACHEPROG`
helper, static binaries for Linux, macOS and Windows on amd64 and arm64. It replaces the Java-only
jk (0.60 and earlier, now `JumpKickOSS/jk-java`).

```
curl -fsSL https://jumpkick.build/install.sh | sh                   # Linux, macOS
curl -fsSL https://jumpkick.build/install.sh | sh -s -- --with-java # the same, the Java pack now
irm https://jumpkick.build/install.ps1 | iex                        # Windows
```

**What it is.** A workbench for coding agents and the people who direct them: one daemon that
builds, tests and answers questions about the code, through the CLI, an MCP server, a dashboard
and an HTTP API. Languages in this release: Java, Kotlin and Groovy through JumpKick Java (jk's own
build: action cache, incremental compiles, test selection, toolchains, packaging, publish), and Go
at intercept depth (`go build` and `go test` stay the truth; jk shares their cache and reads their
results). A repository with a `go.mod` needs no `jk.toml`.

**What replaces what.**
- The installers replace the Java jk's binary in the same home: `~/.jk` is reused in place (its
  store and trust lists are read; its old action records are set aside once, nothing is deleted).
  The Java jk does not update itself into this release; run the installer.
- **Your projects need `jk migrate`, once, and it is one way.** This jk refuses a `jk.toml` or
  `jk-lock.toml` written for jk 0.60 and earlier, naming `jk migrate`. `jk migrate --dry-run` shows
  the plan; `jk migrate` rewrites the manifests (a language's settings under `[java]`), moves the
  starter guard packs to 0.70.0 and converts the lock keeping every version and digest it pins.
  jk 0.60 and earlier cannot build the result: a team moves together, or keeps the migration on a
  branch. `docs/user/java/migrating.md`.
- **The first build after upgrading is cold.** Every action key changed once in this release (an
  action's key now covers where its outputs go), so nothing cached by an earlier build is reused.
- **The Java pack is fetched on first use.** The archives carry `jk`, `jkd` and the pack's small
  stub (25–29 MB); the Java pack's jars (107 MB, the same for every platform) are their own archive,
  fetched and checked against the digest the signed release pins the first time a Java project
  needs them, into `~/.jk/pack-payloads`. A Go-only user never downloads them. `jk pack install
  java` fetches them ahead (CI images, a machine about to go offline); `jk pack install java --from
  <file>` installs a copy on a machine without the network; `jk pack list` says where each pack is.
- **No JDK needed beforehand.** The Java pack's host runs on JDK 25 or newer. When none is on
  the machine, the first Java command downloads Eclipse Temurin 25 for the platform (115–135 MiB,
  from Adoptium's GitHub releases), checks it against the digest this release pins and installs it
  into `~/.jk/toolchains/jdk/`, saying what, from where and how large. `toolchain-download = false`
  (or `JK_TOOLCHAIN_DOWNLOAD=0`) and offline runs refuse, naming `jk toolchain install jdk 25`, which
  works with no JDK present. Windows on arm64 has no pinned build: install a JDK 25 there.
- The plugin SDK (`cc.jumpkick:jk-plugin-sdk` and `cc.jumpkick:jk-host`) is published at 0.70.0 on
  `https://jumpkick.build/repo/`, the version of the binary and the pack. A plugin built against
  SDK X runs on every jk at or above X within the same major version: it forks on its own SDK, which
  the consumer's lock pins (`docs/design/release.md`, "The plugin SDK").

**What works** (each proven by a test through the real binaries; `docs/plan.md`, Status):
- Build, test, run, history, results, details, flaky and slowest, with one scheduler and one
  content-addressed cache across Java and Go in the same workspace.
- The code graph: exact facts from javac, kotlinc, groovyc and `go/packages`, references bound
  across Java, Kotlin and Groovy; outline, usages, find and impact; every answer states its tier and
  what it could not read.
- Rename, proven by re-checking the edited code; anchors for environment and configuration.
- MCP for agent hosts (`jk agents`), the dashboard with its assets in the binary.
- Dependency editing (`add`, `remove`, `lock`, `update`, `outdated`, `why`, `deps`), `install`,
  `publish` with GPG signatures, `native`, `format`, `guard`, `audit`, `deny`, SBOMs, IDE sync (BSP,
  IntelliJ, VS Code); Quarkus, JavaFX, Grails and IntelliJ Platform plugins. Many of these are partial
  against the Java-only jk's options; `docs/parity.md` says which, row by row.
- `jk self update` and `jk self rollback`, verified against the release key; a stale or replayed
  release index and a tampered archive are refused.
- A workspace is one directory however it is reached: through a link (macOS's `/var`, where its
  temporary directory is) and by its real path it is one daemon entry, one pack host and one graph,
  named by its real path in what the daemon answers.
- A JDK (any toolchain) that only the caller's shell names, by `JAVA_HOME` say, is the one `jk
  toolchain list`, `home`, `install` ("installed already"), `pin` and the shell hook see, as the
  build that ran on it did; and the jobs the daemon starts on its own (the code graph's compile
  before an answer, MCP and HTTP jobs) take the install an earlier build bound before they would
  download one, and say so in the daemon's log when they do download. Before, on a Mac whose only
  JDK was named by `JAVA_HOME`, `jk jdk` said no toolchain was found and every graph refresh
  downloaded a JDK into `~/.jk` (300 MB, 5 s).
- `jk ide` keeps the Java host running from reading the members to asking for their model: a sync
  that laid packages down for longer than the host's idle time failed with "member … was not read".
- On Windows, what POSIX refuses by mode is refused by ACL: a trust list (or its directory) another
  principal may write, a login file another principal may read, a daemon directory open to anyone
  else; the refusal names the file, the principal and the `icacls` command that fixes it. The state
  directory jk writes trust lists into is owner-only, so a home outside the profile does not inherit
  `C:\`'s `Authenticated Users: Modify`.
- The Java pack never reads the plugin trust list itself: jkd checks it (by mode, or by ACL on
  Windows, through the file it then reads) and hands the pack its entries, so one check covers
  every platform.
- `jk import` of a Maven build that folds in a profile activated by a `<jdk>` range holds the tests
  to that range (`[java.test] jdk = { version = "17", through = "21", required = true }`) and says
  which profile caused it and how to lift it: commons-text's tests on a machine with only JDK 25 run
  on a JDK 17–21 that jk downloads (`toolchain-download = false` refuses, naming the range and the
  command), not on 25, where 4 of them failed. Profiles that reach nothing the tests run on (a
  build tool's version, compiler arguments) hold them to nothing.
- A red suite run again with nothing changed runs only its failing classes, also when the suite is
  split over several test JVMs, and a narrowed run keeps the suite's split and class walls for the
  next full run. Before, the second run of commons-lang with one failing class ran all 95,955 cases
  again and replayed them on top (162.3 s); now 1 case runs and 95,954 replay (3.4 s).
- `jk test -S com.acme.util` (a dotted name without a wildcard) selects the class of that name or
  the top-level classes directly in that package, as the help says; before it matched only a
  fully qualified class, and a package selected nothing. `com.acme.*` still takes the subpackages.
- On Windows, toolchain discovery finds a Go (any toolchain) reached through a junction, as CI
  runners' tool caches are: before, it was skipped and the first Go build downloaded and installed
  another Go into the store (54 s on a runner; 10.8 s after).
- `run start` (MCP) and `jk dev` take an app that names no port as started after 3 s of quiet
  following its last line, waiting up to 15 s for a first line; before, 3 s after its start, so an
  app slow to print its first line (a loaded machine) was reported started before it listened.
- After a Go verb returns, the code graph's background pass reads the member's own module and
  leaves nested modules no build compiled (sentry-go has 17) to the first question that needs them;
  before, it compiled their dependency trees after `jk build` or `jk test` had returned (85–91 s of
  CPU on sentry-go; 1.1 GiB of go compiles still alive 5 s after the session's last step, now none).
  The member's own module is still read then: on go-sqlite3 a cgo compile (`cc1`) is still running
  5 s after the last step. `jk status` lists such passes. The cost: the first graph question
  afterwards runs the rest (sentry-go's first `jk code status --refresh` 4.5 s, was 0.03 s), or
  answers mixed within its wait and says the pass is running.
- A Java member's dependency resolve no longer fails when a POM it waits for was being read by a
  read that is then cancelled (the end of another solve cancels its read-ahead): it failed with
  `resolving <member>: java.lang.InterruptedException` (seen twice on loaded 4-CPU CI runners);
  it now reads the POM itself. A resolve jkd cancels ends as cancelled, not as a member's error.

**Refused in this release**, each stopping before any work with a message that says so:
- Android: a member with an `[android]` table, `jk import` of a Gradle build that Gradle would
  build as Android (a project it includes applies the Android Gradle Plugin or Kotlin's Android
  plugin; the refusal names those projects), and `jk android` (build it with Gradle and AGP
  meanwhile). A root's `apply false`, a version catalog entry, `pluginManagement` and a project
  included only when an Android SDK is configured are not Android: mockito imports and builds.
- Third-party build plugins by coordinate: a plugin is declared by path and pinned by its digest
  (`[java.plugins] x = { path = …, sha256 = … }`) and runs only after `jk trust plugin`.
- `jk native` of a Quarkus application and `jk native` or `jk image` of a JavaFX application.

**How it measures** (committed figures only): on the 18-project scoreboard (`docs/scoreboard.md`,
2026-12-01, one run each) every project builds as imported, guard is green on all eighteen, and no
project's tests are red where its own tool's are green (mockito, refused at import by the first
form of the Android refusal, was re-run with the narrowed one: the same 23 manifests, mockito-core
2213/0/74, guard green). The self-host build of jk's Java tree
(`e2e/BENCH.md`): cold 36.7–37.3 s, no-op 0.10–0.14 s, body edit 0.41–0.45 s, ABI edit 10.1–10.6 s.
A seven-step working session per project (`docs/scoreboard.md`, "Session series", 2026-12-02, one
run each: cold build, build again, two edits, test, test again, an edit and test): jk's session
takes less wall time than Maven's on all ten Maven rows (1.43–4.57×) and than Gradle's on its three
(1.15–2.12×), and ties the go command on the five Go rows (0.97–1.01×); jk keeps jkd and a pack host
resident on the Java rows (260–705 MiB at rest) and jkd on the Go rows (42–92 MiB, go-sqlite3 398
with its cgo pass) where Maven and go keep nothing.
Where it is slower or heavier than the Java-only jk or the project's own tool, `docs/scoreboard.md`
("What this run says") and `e2e/BENCH.md` say so, row by row.

**Known gaps.**
- Known issue, fixed in 0.70.1: with no Go 1.24 or newer installed, a module whose `go` line is
  older than 1.24 fails its build with `flag provided but not defined: -json`. Install a current Go
  (or write `[go] version = "1.24"` in its `jk.toml`) until then.
- macOS and Windows: CI's daily run checks both and runs the end-to-end suite on both without the
  Java pack; the Java pack's suites, the self-host build and the scoreboard run only on Linux, and
  the daemon as a user service is systemd only.
- The macOS binaries are not notarized (a browser download is quarantined; `curl`, the installers
  and Homebrew are not). The Windows executables are Authenticode-signed; a new signature's
  SmartScreen reputation builds with use.
- No JDK ships: the Java harness needs JDK 25 or later and installs one when none is found.
- Driving an unmodified Maven or Gradle build is the next thing after this release; Git and path
  dependencies, `jshell` and plugin-declared verbs are not built, and `jk dev` is partial (an app
  and its `[dev.sidecars]`; no class reload, no whole root as a stack) (`docs/parity.md`).
- Homebrew and Scoop: `jk.rb` and `jk.json` are in the release; the tap and the bucket are new.

**Verifying a download.** `SHA256SUMS.sig` and `latest/LATEST.sig` are ed25519 signatures by the
release key that the installers and `jk` build in; `SHA256SUMS` lists every archive, the Java pack's
archive and the plugin SDK's file list (`jk-repo-0.70.0.sha256`). Each also carries a Sigstore
bundle (`<file>.sigstore.json`, keyless, this repository's release workflow) and SLSA build
provenance (`gh attestation verify <file> --repo JumpKickOSS/jk`).
