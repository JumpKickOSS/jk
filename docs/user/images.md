# Container images

`jk image` makes a container image of every program in the workspace, and of a front end no program
ships. It needs no Dockerfile and no Docker.

```
jk image                          # into the engine on PATH (docker, podman, nerdctl)
jk image --tarball shop.tar       # to a file
jk image --registry ghcr.io/acme  # pushed; or [image] registry in jk.toml
jk image -m web                   # one member's
```

## A backend and its front end

Go or Java behind either kind of front end works the same way: put both in one workspace, and one
`jk image` makes them all.

| | Static front end (Vite, Angular, …) | Node server (Next.js, Nuxt, SvelteKit) |
|---|---|---|
| **Go backend** | two images, or one: the program embeds the build (`//go:embed all:web/dist`) | two images |
| **Java backend** | two images, or one: `web.workspace = true` in `[java.dependencies]` puts the build under `static/` in the jar | two images |

- **One image** is the default as soon as the backend takes the front end in: the front end gets no
  image of its own until its `jk.toml` has an `[image]` table, or `-m` names it. A Node server needs
  Node and a process of its own, so it is always a second image.
- **Two images:** the front end finds the backend by the name you start it under. A Node server reads it
  from a variable of yours. nginx takes it from a file of yours, in the front end's `jk.toml`:

  ```toml
  [image.files]
  "nginx/api.conf" = "/etc/nginx/site.d/api.conf"   # location /api/ { proxy_pass http://api:8080; }
  ```

  ```
  podman network create shop
  podman run -d --network shop --name api shop-api:1.0.0
  podman run -d --network shop -p 8080:8080 shop-web:1.0.0
  ```

  Start the backend first: nginx looks its name up once.

## What is in an image

| The project | Its image |
|---|---|
| a static front end (Vite, Angular, a static Next.js or SvelteKit) | nginx, user 101, port 8080; an unknown path answers `index.html` |
| Next.js with `output: "standalone"`, Nuxt, SvelteKit with adapter-node | Node of the project's major version, user 65532, port 3000 |
| a Go program | the program alone, user 65532; built without cgo |
| a Java program | a JRE of the project's Java level and `java -jar` in `/app`, user 65532; `[java.image] aot-cache = true` trains a startup cache with that JRE, for a faster start; off Linux that needs a container engine ([java/packaging.md](java/packaging.md)) |

A program that writes files needs a volume or `/tmp`: its own directory belongs to root.

## Settings

Settings are optional: `[image]` in `jk.toml` has the base, name, registry, tag, user, ports,
variables, labels, platforms and more files ([`docs/manifest.md`](../manifest.md), "Images").

- **Platform:** an image is for `linux/amd64` on every machine, Apple silicon among them, so that a laptop
  and CI make the same one. For arm64 (an arm64 server, or to run it on an Apple silicon Mac without
  emulation), write `platforms = ["linux/arm64"]` in `[image]`.
- **Two platforms:** `platforms = ["linux/amd64", "linux/arm64"]`. A Node package that is compiled when
  it is installed cannot be built for the other one: jk names it and stops.
- **A private registry:** jk uses the login `docker login` or `podman login` stored. Where that is a
  credential helper, jk runs it. A registry named with a login in it (`user:password@…`) is refused.
- **The same image everywhere:** the same sources, base and Go release (`toolchain` in `go.mod`) give the same
  digest on any machine. Name the base by its digest (`…@sha256:…`) to keep it from moving.
- **Offline:** `--offline` builds on a base jk has already fetched.
- **Agents:** the MCP `build` tool with `kind=image` writes the image to a file and answers its path. It
  never pushes.

Only layers the registry lacks are sent. A pushed image carries a statement of how it was built, and a
Java program's a bill of materials, as documents beside it in the registry; `[image] referrers = false`
sends none. jk signs no image (`--sigstore` is refused).
