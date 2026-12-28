# Layout (Java)

Layout is the directory shape, not a manifest key. Traditional: `src/main/java`, `src/test/java`, `src/main/resources`. Simple: `src/`, `test/`, `resources/`. A member's Java settings live under `[java]`: `version` (the language level, `--release`), `group`, `[java.dependencies]`, `[java.test]`, `[java.application] main` (what `jk run` starts), `[java.javac]` (compiler options and plugins such as Error Prone), `[java.kotlinc] args` (Kotlin compiler arguments).

Kotlin, Groovy and Scala sources sit beside them (`src/main/kotlin`, `src/main/groovy`, `src/main/scala`) and compile with the Java ones; one member does not mix Kotlin and Groovy.

Outputs are each member's own; the action cache restores what did not change, and `-F` redoes it.
