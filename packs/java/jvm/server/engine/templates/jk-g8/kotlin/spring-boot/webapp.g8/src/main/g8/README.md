# $name$

A Kotlin Spring Boot API and a Vite + React single-page app, in one JumpKick workspace of two modules:

```text
app/   the service: GET /api/hello, and the SPA served from classpath:static with a fallback
web/   the front end: Vite + React + TypeScript; no JVM sources, only the bundle it produces
```

## The classpath seam

`web` is a **node module**: its `jk.toml` declares `node = 24` and nothing else. `jk build`
provisions that Node.js, installs from the committed `package-lock.json`, runs the `build` script and
packages Vite's `dist/` under `static/` in the module's jar. `app` depends on the module
(`web = { workspace = true }`), which puts the bundle on the app's classpath; Spring Boot serves
`classpath:/static/` by default, so `index.html` and the hashed `assets/` are reachable with no copy
step between the two builds. Every step is cached: a second `jk build` installs and bundles nothing.

`SpaFallback` handles client-side routing: a `GET` (or `HEAD`) that reaches no handler and no static
file, sits outside `/api`, has no file extension in its last segment, and accepts HTML gets
`index.html` with `Cache-Control: no-store`, so a deep link or a reload lands in the SPA's router.
Everything else that misses — `/api/...`, a missing `.png`, a `POST` — is a 404 problem detail. `/`
itself is Boot's welcome page, the same `index.html`.

## Build

```bash
jk build          # Node.js, the bundle and the app; app's tests drive it over HTTP
jk run -m app     # http://localhost:8080
```

The app's tests check `/api/hello`, a `/api` miss, and — when the bundle is present — that a client
route returns the shell. `jk image -m app` builds an OCI image on a JRE base; `aot-cache = true` (`[java.image]` in
`app/jk.toml`) adds a startup cache for a faster start, which off Linux needs a container engine.

## Develop

```bash
jk dev
```

`jk dev` at the root recompiles and restarts the JVM on change **and** runs `web`'s `dev` script
beside it on the locked Node.js: the Vite dev server, with `/api` proxied to `:8080` and hot reload
for the front end. JumpKick infers it from `app`'s dependency on `web`, so there is no sidecar to declare.
It waits for `http://localhost:5173` to answer before printing the front door, prefixes each line
with the module that wrote it, and stops both on Ctrl-C. `jk dev -T` in `app/` runs the app alone.

## Tiers and guards

No Kotlin compiler plugins are wired: `Application` is `open` itself because `@SpringBootApplication`
is a `@Configuration` Spring subclasses at runtime.


`jk test` is the fast tier; `jk test -s integration` (or `network`, `slow`, `bench`) runs the
tests tagged with that cost, and `jk test -g` runs the fast tier and `integration` together. House rules come from the `spring` pack plus the `monorepo` pack's
workspace-shaped rules (`jk-guards.toml`); `jk guard explain` lists them, and a failure's `Instead:`
line says what to do.
