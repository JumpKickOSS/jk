# Container images

`jk image` makes a container image of every program in the workspace, and of a front end no program
ships. It needs no Dockerfile and no Docker.

```
jk image                          # into the engine on PATH (docker, podman, nerdctl)
jk image --tarball shop.tar       # to a file
jk image --registry ghcr.io/acme  # pushed; or [image] registry in jk.toml
jk image -m web                   # one member's
```

| The project | Its image |
|---|---|
| a static front end (Vite, Angular, a static Next.js or SvelteKit) | nginx, user 101, port 8080; an unknown path answers `index.html` |
| Next.js with `output: "standalone"`, Nuxt, SvelteKit with adapter-node | Node of the project's major version, user 65532, port 3000 |
| a Go program | the program alone, user 65532; built without cgo |
| a Java program | [java/packaging.md](java/packaging.md) |

A front end that a program embeds, packs in its jar or names in `[image.files]` ships there: it gets
no image of its own until its `jk.toml` has an `[image]` table, or `-m` names it.

Settings are optional: `[image]` in `jk.toml` has the base, name, registry, tag, user, ports,
variables, labels, platforms and more files ([`docs/manifest.md`](../manifest.md), "Images").

- **Two platforms:** `platforms = ["linux/amd64", "linux/arm64"]`. A Node package that is compiled when
  it is installed cannot be built for the other one: jk names it and stops.
- **A proxy, or other nginx settings,** for a static site: a file the server block includes.

  ```toml
  [image.files]
  "nginx/api.conf" = "/etc/nginx/site.d/api.conf"
  ```

- **A private registry:** jk uses the login `docker login` or `podman login` stored. Where that is a
  credential helper, jk runs it.
- **The same image everywhere:** the same sources and base give the same digest on any machine. Name the
  base by its digest (`…@sha256:…`) to keep it from moving.
- **Offline:** `--offline` builds on a base jk has already fetched.
- **Agents:** the MCP `build` tool with `kind=image` writes the image to a file and answers its path. It
  never pushes.

Only layers the registry lacks are sent. jk signs no image it builds itself (`--sigstore` is refused).
