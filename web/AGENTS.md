# The dashboard (`web/`)

Two dashboards live here while the second takes over from the first:

| Path | What |
|---|---|
| `static/`, `test/` | The Vue dashboard jkd serves at `/`: no build step, its libraries vendored in `static/vendor`, its suites run by `node --test` (`scripts/ci/checks.sh`) |
| `src/`, `index.html`, `vite.config.ts` | The Solid 2 application jkd serves at `/next/`: TypeScript, Vite, Tailwind 4, Kobalte 2 |
| `dist/` | The application's build (ignored but for `.gitkeep`), embedded by `embed.go`; empty, jkd answers that its dashboard was not built |
| `licenses/` | The licence texts of the npm packages that ship; written by `jk-dist notices` |

The rules below are the application's. Solid 2 is not Solid 1: read `node_modules/solid-js/skills/`
before writing a component.

## Rules

1. **Never destructure props.** `props.name` is read inside JSX or another tracked scope; `merge`
   gives defaults, `omit` forwards the rest. ESLint refuses a destructured prop.
2. **Read a signal only where it is tracked.** A read at a component's top level sees one value for
   ever. `src/testing/setup.ts` turns Solid's diagnostics into test failures: fix the read, do not
   silence it.
3. **`createEffect` takes two functions.** The first computes and is tracked; the second applies, is
   not tracked, and returns its cleanup. For work once after mounting, `onSettled`.
4. **Key every list that is rebuilt.** `<For each={rows()} keyed={(r) => r.id}>`: item and index are
   then accessors. An unkeyed `For` goes by object identity, so a fetch's new objects remount every
   row and lose focus, hover and scroll. Never `.map()` a reactive list in JSX.
5. **Load heavy parts lazily**: an editor, a grammar, a graph or a dialog few open is a dynamic
   `import()` behind `<Loading>`, never part of the first bundle.
6. **No endless animation of its own.** A spinner or pulse costs a full-rate frame of the window for
   as long as it runs. There is no shared clock yet: the first one that needs to run on brings it
   (one timer, only on screen, only while the window shows), and the others join it. An idle page
   draws nothing.
7. **Nothing from another origin.** Fonts, scripts and styles come out of the bundle.

## Packages

- A package whose code ships is in `dependencies`, everything else in `devDependencies`: the notices
  and the licences follow that line, and the build fails when a tool's code ends up in a chunk
  (`scripts/ships-dependencies.ts`).
- Versions are exact and the latest stable; one that is not says in `package.json`'s `"//"` what it
  waits for. A new package needs the maintainers' agreement.
- No package's install script runs (`.npmrc`); none needs one.
- After a change to the lock file, `npm ci`, then
  `go run ./internal/release/cmd/jk-dist notices` from the root.

## Checks

`jk build` at the root builds this member, then the Go module that embeds it. `jk test -m web` runs
the type check, ESLint (a warning fails) and Vitest; `scripts/ci/web.sh --test` does so with the
released jk that CI and the release use. `npm run dev` serves the application alone, without jkd.
