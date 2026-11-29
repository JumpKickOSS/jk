## Java

A package is `group:artifact` (`org.slf4j:slf4j-api`), or its artifact alone when that is unique; `maven:group:artifact` is the same package. A version in `[java.dependencies]` is an exact pin; a platform's BOM can manage it. Scopes: `main`, `test` (`[java.test-dependencies]`), `runtime`, `provided`, `processor`. `[java] version = N` is the language level (`--release`): do not pick an older JDK to emit older bytecode.
