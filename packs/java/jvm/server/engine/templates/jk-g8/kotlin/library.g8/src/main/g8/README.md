# $name$

A published Kotlin library. The house rules come from the `library` starter pack (`jk-guards.toml`,
`[guards] extends`): `jk guard explain` lists them, and a guard failure's `Instead:` line says
what to do.

```bash
jk test          # unit tier
jk build         # jar with git.properties, plus sources and javadoc jars, under target/
jk publish -U    # dry-run: the plan, nothing uploaded; `[publish] repository` is the target
```

The javadoc jar is Dokka's javadoc-format output, the form a Maven Central release expects;
`[java.dokka] version` names the Dokka release and `jk update` moves it.

`jk test` is the fast tier; `jk test -s integration` (or `network`, `slow`, `bench`) runs the
tests tagged with that cost, and `jk test -g` runs the fast tier and `integration` together.
