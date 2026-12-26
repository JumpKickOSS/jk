# Finishing an import (Java)

`jk import` writes `jk.toml` from a Maven or Gradle build and covers the common cases. Custom build logic, unusual plugins and quirks are left to you: an import is done when jk builds and tests what the old build did, not when the verb returns.

1. Read the import's report: every warning is something it did not carry over. Keep the old build's files; they are the reference.
2. `jk build`, fix the first problem in `jk.toml`, rerun. A missing class is a dependency or a generated source; a missing resource, a filter or a copy step.
3. `jk test`, and compare the number of tests with the old build's (`mvn test`, `./gradlew test`). Fewer means a suite, a name pattern or a JVM argument was lost.
4. A custom step: first a `[java]` setting that does it (`jk skill layout`, `packaging`), then a build plugin (`[java.plugins]`). Do not drop it silently, and do not call Maven or Gradle from the build.
5. Say what you changed by hand and what still differs. Delete the old build's files only when asked to.
