# JDK

The pack runs on JDK 25 or newer and finds installs on this machine; MCP `toolchain(action=list)`* shows them. Prefer `[java] version = N` (the language level) over `[java] jdk = …` (one install): the newest JDK compiles for older levels. Do not install JDK 17 or 21 just to target those levels.

Tests run on the member's JDK, each suite in a JVM of its own. `jk run` starts `[java.application] main` on it.
