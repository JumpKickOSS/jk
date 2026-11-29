# Layout (Java)

Layout is the directory shape, not a manifest key. Traditional: `src/main/java`, `src/test/java`, `src/main/resources`. Simple: `src/`, `test/`, `resources/`. A member's Java settings live under `[java]`: `version` (the language level, `--release`), `group`, `[java.dependencies]`, `[java.test]`, `[java.application] main` (what `jk run` starts), `[java.javac]` (compiler options and plugins such as Error Prone).

Kotlin, Groovy and Scala sources are not compiled by this pack yet.

Outputs are each member's own; the action cache restores what did not change, and `-F` redoes it.
