# Container images

`jk image` for every language: jkd builds the image, a pack says what goes in it. No JVM, no
Docker, no Dockerfile. What a person writes is in [`docs/manifest.md`](../manifest.md) ("Images");
this is why it is so, and the contract.

Status: the contract, the builder, and the images of the Java, Go and Node packs are in place.

## Who does what

- The **pack** knows the language: which programs a member has, the files each needs, how it starts,
  a base image that runs it. It answers that as data (`PlanResult.images`) and builds nothing.
- The **core** (`internal/pipeline/images.go`) merges the manifest and the command line over the
  pack's answer, decides which images are made, and plans the steps around the pack's own:
  `core:image-base` (the base, resolved to a digest), `core:image-files` (the base's files laid out,
  for a pack that runs something on them), `core:image-layer` (one compressed layer) and
  `core:image` (the image: pushed, loaded or written).
- The **builder** (`internal/image`) makes layers, the image's configuration and manifests, and
  speaks to registries. It knows no language and no manifest.

## The contract

`plan/actions` for the verb `image` carries each member's merged `[image]` settings
(`PlanInput.image`), and its answer may hold `images`:

| Field of `ImagePlan` | What |
|---|---|
| `member`, `program` | whose image, and which of its programs (a member may have several) |
| `base` | the pack's default base; `{name}` stands for `vars[name]`, in the manifest's `base` too |
| `layers` | in order (with none, and no `base`, the member only offers its `output`), what changes least first; each a name, entries and, when it is of one platform, that platform |
| `entrypoint`, `workingDir`, `user`, `ports`, `env` | the configuration's defaults; no entrypoint keeps the base's |
| `output` | what another image's `[image.files]` takes when it names this member |
| `onBase` | the pack's own actions that run on the image's base, each for one platform: such an action takes an input of role `image-base`, a directory jkd fills with `base.json` (the base's digest and configuration) and `root/` (its files) |
| `attach` | documents a pushed image carries: a media type and the input that holds it |
| `rides` | the member may ship inside another program (a front end): see below |

An entry of a layer is one source and where it goes. The source is an action input (a path, a glob,
another action's output, a resolved package) or `text`, a file the pack writes itself. `sub` takes a
part of a directory and `exclude` leaves some out. `served` marks files a web server sends: their
times then come from their content (below).

jkd checks the answer as it checks actions: every source must exist in the plan, every destination
be absolute.

### Which members get an image

Every program, and every front end nobody else ships. A front end whose output another member's
program takes in (embedded in a binary, packed in a jar, named by its `[image.files]`) rides there
and gets none, unless its own `jk.toml` writes `[image]` or it is named by `-m`. The core decides it
from the plan's edges, so no pack knows about another. A library gets none.

## Reproducible

The same inputs give the same digest on any machine. A Go release and a major version of Node are inputs:
`toolchain` in `go.mod` holds every machine to one Go.

- Entries are sorted; owner 0:0; mode 0755 for a directory, for a file that starts with `#!` or an
  ELF header, else 0644. The mode comes from the content because Windows has no executable bit.
- Every time is one second past the epoch, and `created` the epoch. A served file's time is
  derived from its content instead: web servers make a file's ETag of its time and size, so with one
  fixed time a changed page of the same length would be taken for the old one.
- Layers are compressed by Go's own gzip at one level. The builder's version is in every key: a Go
  release that compresses otherwise bumps it.
- The base's digest is the content of `core:image-base`'s output, so it is in the image's key by the
  same rule as any input. A base named by a tag is asked for on each `jk image`; one named by digest
  (`…@sha256:…`) never is once held.
- The default platform is `linux/amd64` on every machine, never the machine's own.

Layers and archives are cached and restored as any step's output. A push or a load is a side effect
and always runs; a push asks the registry first and sends only what it lacks.

## Bases

The defaults, looked at on 2026-12-26 (linux/amd64, compressed):

| For | Base | Why |
|---|---|---|
| a static site | `docker.io/nginxinc/nginx-unprivileged:stable-alpine-slim` | 8 MB; user 101, port 8080; nginx's own image and stable line. The official `nginx` starts as root; Caddy is 25 MB and root |
| a Node server | `gcr.io/distroless/nodejs<major>-debian13:nonroot` | 46-62 MB against `node:<major>-slim`'s 81-87; user 65532; no shell or package manager; rebuilt with Debian's security fixes for the life of the Node line |
| a Node server on a line distroless has none for (odd majors) | `docker.io/library/node:<major>-slim` | the official image, run as 65532 |
| a Go program | `gcr.io/distroless/static-debian13:nonroot` | 1 MB: certificates, time zones, a user; `scratch` has no certificates, so an HTTPS call fails |

Their layers are blobs in jk's store, held while an image used them in the last 30 days. Offline, a held base
works; one that is not held is an error saying to run once online.

## Registries and logins

The registry client is jk's own (`internal/image/registry.go`). It uses
`github.com/google/go-containerregistry` for references, manifests and configurations (`name`, `v1`,
`v1/types`), and not its `remote`: that package needs `authn`, which brings the Docker CLI's
configuration packages, a credential-helper library and logrus into the daemon for reading one JSON
file. What remains is a token exchange, uploads and mounts.

A login is looked for in this order: jk's own store (the registry's host), then the files Docker and
Podman keep (`$REGISTRY_AUTH_FILE`, `$DOCKER_CONFIG/config.json` or `~/.docker/config.json`,
`$XDG_RUNTIME_DIR/containers/auth.json`, `~/.config/containers/auth.json`), with their
`credHelpers` and `credsStore` programs. It is found with the job's environment, not the daemon's.

- It goes to the registry it was found for, and to the token service that registry names, over HTTPS.
  A redirect to another host (a blob on a storage service) is followed without it. A redirect from
  HTTPS to HTTP is refused.
- Plain HTTP only to this machine (`localhost`, a loopback address).
- It is among the job's secrets from the moment it is read, so no line, record or report shows it. It
  is in no key. An error never holds a URL's query, where storage services put signatures.

## What a push attaches

Every pushed image carries a statement of how it was built (in-toto, SLSA provenance: the base's
digest, the packages of its layers, the commit), and the documents its pack named in `attach`. They
are attached by the referrers API, or by the index `sha256-<digest>` where the registry has none.
The image is pushed first: when an answer about a document cannot be read or is refused, the push has
still succeeded, and says in a warning that the documents are missing. `[image] referrers = false`
attaches none.

## Node servers

`node:image` lays the server out per platform (`node_modules` apart from the application, so a
change of the code moves a small layer):

- Next.js `output: "standalone"`: the standalone tree, `.next/static` and `public`. In a workspace
  Next.js puts its server below the member's path: `server.js` at the top starts it. Nuxt: `.output`.
  Both hold the packages they need.
- SvelteKit with adapter-node: `build`, `package.json`, and a production install of the lock
  (`npm ci --omit=dev` and its like) for the image's platform.
- Every `.node` file is checked: it must be ELF, of the image's architecture and C library. A package
  that ships per-platform builds as optional dependencies (sharp, `@img/sharp-linux-x64`) is swapped for
  the image's; any other is refused by name.

## Java programs

A program is its thin jar and its runtime jars, started with `java -jar <name>.jar` in `/app`. The
jar's manifest names the class to start and lists `libs/` in the order the lock resolved, so two jars
with one class answer as they do under `jk run`. A wildcard (`libs/*`) leaves that order to the
directory. Layers, what changes least first: `libs` (released packages), `snapshots` (snapshots and
the workspace's own libraries), `app` (the jar), `aot`. A Quarkus program is its fast-jar tree:
`lib/` in one layer, the rest in another.

`[java.image] aot-cache = true` trains a startup cache (Java 25 and later;
without linked classes on a JVM that refuses its own cache of them, as BellSoft's 26 does). The step runs the
program once with the base's own JVM (`core:image-files`), on files with the times and the paths
they have in the image: the JVM refuses a cache whose jars differ in either. It runs on the machine
itself when that can run the base's files (Linux of the same architecture), else in a container of a
local engine; with neither it fails and says so. It is skipped, with a warning, for an image of
several platforms or a base below Java 25.

A push attaches a CycloneDX bill of materials of the runtime packages.

## Go programs

Each main package is built for the image's platform with `CGO_ENABLED=0`, `-trimpath` and no
version-control stamp, whatever the machine (`[go.image] programs` picks among several): a checkout's path or commit would otherwise be in the
binary. A program that needs cgo is refused, naming the package that uses it: the default base has
no C library, and cross-compiling C needs a toolchain jk does not manage. `[go] cgo = false` says the
program works without it (a package with a pure Go fallback).

## Static sites

The site is under `/usr/share/nginx/html`, served by nginx as user 101. An unknown path answers `index.html`, for the client-side
router; an unknown file of an asset's kind (`.js`, `.css`, an image, a font) answers 404, so a
missing script is not a page of HTML. Every answer says `no-cache` with an ETag: a browser asks each
time and is told 304. A project adds its own settings, a proxy to its API say, as files the server
block includes:

```toml
[image.files]
"nginx/api.conf" = "/etc/nginx/site.d/api.conf"
```

## Not here

- No Dockerfile, no commands run inside the image: every layer is files.
- `--sigstore` is refused: jk has no client that signs with it.
- MCP's `build` tool with `kind: "image"` writes the image to a file and answers its path. It never
  pushes or loads: sending an image somewhere is a person's command.
