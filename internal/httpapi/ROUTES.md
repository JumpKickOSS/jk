# jkd HTTP routes

One model for the socket and HTTP: a route's JSON body is the client contract's params or result
for the equivalent method (`protocol/schema`), passed through as raw JSON. The daemon supplies the
behaviour through the interfaces in `backend.go`; a route whose interface the daemon did not give
answers **501** `{"error": "not served by this daemon", "code": -32010}`.

The Java predecessor of each route is from `server/engine/.../http` and `docs/contributors/http.md`
in the Java repository.

## Gates (every request, in order)

| Gate | Rule | Java |
|---|---|---|
| Safe headers | `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `X-Frame-Options: DENY`, `Cross-Origin-Opener-Policy` and `-Resource-Policy: same-origin` on every answer | nosniff on every answer, `DENY` on static only |
| Closing | 503 once `Shutdown` began | same |
| Host | IP literal, `localhost`, `os.Hostname()` or `Options.Hosts`, with the listener's port when a port is given; else **421** (DNS rebinding) | `HostCheck.allowed`, same rule |
| Origin | An `Origin` that is not `http://<Host name>:<listener port>` (so `null`, another port, another loopback spelling), or `Sec-Fetch-Site: cross-site` / `same-site`, is **403** on **every** method, before the token is read. No `Access-Control-*` header is ever sent | Java checked Origin only on non-GET/HEAD and on `/mcp`; jkd checks it on every request, and also reads Fetch Metadata |
| Admission | ≤ `MaxStreams` event streams (32) and ≤ `MaxRequests` other requests (64); past either **503** + `Retry-After: 1` | `HttpAdmission` lanes (rpc, web SSE, MCP SSE) |
| Body | `MaxBodyBytes` (64 KiB) via `MaxBytesReader`, past it **413** `{error, maxBytes}`; a body must arrive within `BodyTimeout` (30 s) | `HttpRequests.MAX_BODY_BYTES`, `BODY_DEADLINE` |
| Token | `Authorization: Bearer <token>` (scheme case-insensitive), constant-time; `?access_token=` only on the GET of `/api/events` and `/api/jobs/{id}/events` (EventSource cannot send headers) and, on a mounted handler, on a GET that accepts `text/event-stream`. **401** + `WWW-Authenticate` | `HttpTokenGate`, same |
| Paths | A route that takes a directory or file from the request (`dir` in a query or body, a job's `build.targetDir`, `cacheDir`, `audit.vex`, `image.tarball`, a history id's workspace, the path keys a pack declares in its section of a job's `build.packs`) declares it (`confine.go`); each must be absolute (**400**) and pass `Options.Confine` both cleaned and as the kernel walks it (**403** naming the reason). jkd's Confine: inside a workspace it serves (opened, or in the journal) or `[agent] roots`, by real path (`mcp.Confinement.Allows`, MCP's test). On Windows `\` alone and `C:x` are relative (**400**); another drive, a share (`\\host\share`, refused without being opened) and a device path are outside (**403**); a short 8.3 name is its long name. A `build.packs` key its pack's descriptor does not list in `requestKeys` (or a section of a pack that is not loaded or declares none) is **400** naming the key (`Options.PackPaths`, `pack.ConfinedRequestPaths`) | Java took any `dir` |
| Epoch | A request carrying `X-Jk-Engine-Epoch` that names another process (`version@startedAtMillis`) is **409** `{error: "engine-epoch-mismatch", engineEpoch}`. Exempt: `/api/status` (which sends the epoch in that header), `/api/events`, `/api/identity` | Java also refused a *missing* header after bootstrap; jkd lets a request without it pass (the CLI, curl) since the gate is about tab consistency, not access |
| Writes | Every write carries a deadline (`WriteTimeout`, 30 s per write; large bodies in 64 KiB slices), so a client that stops reading is cut off; no whole-response timeout (it would cut streams). Header reads 10 s / 64 KiB, idle keep-alive 2 min | `WriteDeadline` |

Errors are `{"error": "<message>", "code": <JSON-RPC code>, "data"?: …}`. Code → status: -32700/-32600/-32602 → 400, -32601/-32009 → 404, -32007/-32001 → 409, -32008 → 403, -32010 → 501, -32002/-32004/-32005/-32800 → 503 (+`Retry-After` for the first three), -32003 → 504, -32006 → 507, anything else → 500.

## Routes

| Route | Body / answer | Client-contract method | Java predecessor |
|---|---|---|---|
| `GET /api/identity` | `Options.Identity`, **no token** (names nothing secret) | — | `GET /api/identity` |
| `GET /api/status` | `StatusResult`; header `X-Jk-Engine-Epoch` | `daemon/status` | `GET /api/status` (Java fields: heap, worker JVMs, MCP counts, `engineEpoch` in the body) |
| `POST /api/jobs` | `SubmitParams` → **202** `JobOutcome` (status `detached`, `job`). Only the verbs of `Options.JobVerbs` (default `DefaultJobVerbs`: the build and check verbs; not `run`, `publish`, `install`, `uninstall`, `image`; the operator sets `[agent] http-verbs`), else **403**. `env` dropped (the daemon's minimal environment); `detach` forced true; `trigger` defaults `web`, `origin` `http-<n>`. An outward verb the operator allowed answers **202** `{status: "needs-decision", decision, question, answer}` and starts once a person accepts the decision (`[agent] confirm-outward = false` turns that off). Same-project job in flight: 409 with its job in `data` | `job/submit` (detached) | `POST /api/build` (its own field set: `kind`, `modules`, `classes`, `skip_tests`, …) |
| `GET /api/jobs/{id}` | `JobInfo.Summary` (a `JobSummary`) | `daemon/status` `jobs[]` entry | — (Java had only the history row) |
| `POST /api/jobs/{id}/cancel` | optional `{}` → `CancelResult` | `job/cancel` `{job}` | `POST /api/cancel {jid}` |
| `POST /api/cancel` | `CancelParams` (`job` or `dir`) → `CancelResult` | `job/cancel` | `POST /api/cancel {jid \| dir}` |
| `POST /api/jobs/{id}/suspend` | → `ControlResult` | `job/suspend` | socket only (`job-control-request`) |
| `POST /api/jobs/{id}/resume` | → `ControlResult` | `job/resume` | socket only |
| `GET /api/jobs/{id}/events` | SSE, `id:` = seq, `event:` = type, `data:` = the event object. Starts after `Last-Event-ID` / `?lastEventId=`, or at `?fromSeq=`. Ends after `job-finished`; a reconnect that has everything is **204** (EventSource stops) | `job/attach` | none: Java's per-job view was MCP `GET /mcp?jid=` |
| `GET /api/events` | SSE, the dashboard stream (below) | — | `GET /api/events` |
| `POST /api/events/{stream}` | `{visible, focused, lastInputAgoMs, permission}` → `{}`; 404 once the stream ended | — | `POST /api/events/<stream>` |
| `GET /api/project?dir=&member=` | `ProjectInfo` (unknown query parameters are 400) | `project/info` | `GET /api/project?project=<id>&dir=` (a Java card: `projectId`, `coord`, `checkouts`) |
| `GET /api/project/model?dir=&view=` | the first serving pack's IDE model document (`IdeModel.model`) after a sync; `view` is the pack's word (the Java pack's `jdt`: one Eclipse project per member, what the VS Code extension imports) | `ide/model` | `GET /api/project/model?dir=` (always the JDT projects) |
| `GET /api/history?dir=&before=&since=&limit=` | JSON array of build records, newest first (limit 1..500, default 200) | — (journal) | `GET /api/history` |
| `GET /api/history/{id}` | one build record; `{id}` is the record's `id` from `GET /api/history`, `<build>@<absolute workspace>`, escaped as one segment (`/` as `%2F`); another shape is **400** | — | `GET /api/history?id=` |
| `GET /api/history/{id}/details` | the details transcript, the daemon's media type; `{id}` as above | — | `GET /api/history/artifact` (by name) |
| `GET /api/config` | `{path, parseError?, rows: [{key, default, value, overridden}]}` | — | `GET /api/config` |
| `GET /api/toolchains` | the toolchain store's listing | — | none (Java: `jk jdk` on the socket) |
| `GET /api/decisions` | `{decisions: [...]}` | — | `GET /api/decisions` |
| `GET /api/decisions/{id}` | one decision | — | `GET /api/decisions/<id>` |
| `POST /api/decisions/{id}` | `{action: "accept"\|"decline", answers?}` → the settled decision; 409 already settled | — | `POST /api/decisions/<id>` |
| any other `/api/…` | token first, then **405** + `Allow` when another method routes there, else **404** | — | `ApiRouter` |
| `/mcp`, `/mcp/…` (`Server.Mount`) | the mounted handler, behind the same gates (Origin on every method, token, body cap) | — | `McpFront` |
| everything else | the dashboard's files (`static`) | — | `StaticContent` |

`HEAD` of a JSON read answers its headers alone; `HEAD` of an event stream is 405.

## The dashboard stream (`GET /api/events`)

- Frames come from `Server.Publish(type, data)`: the daemon publishes every job event (data = the
  event object, with `job` and `seq`) and its dashboard frames: `status` (a `StatusResult`, every
  2 s while a dashboard watches, and first in every snapshot so the vitals panels draw at once) and
  `decision` (when one is answered). `notice`, `session`, `episode`, `action` and `cache` are not
  published by jkd yet. `id:` is a daemon-wide frame id
  seeded from the process start in microseconds, so an id from an earlier daemon is never taken for
  a position in this one.
- The first frame is `presence` `{stream, every}`, repeated every `PresenceEvery` (15 s);
  `Server.DeliverTo(stream, …)` reaches one tab (a `notify`). Presence frames carry no id.
- Reconnect: a `Last-Event-ID` (or `?lastEventId=`) the replay ring (2048 frames / 8 MiB) still
  holds gets every frame after it. Any other connect gets `Snapshotter.Snapshot` first: per live job,
  its events compacted, folded idempotently by the page.
- A quiet stream writes `: heartbeat` every `Heartbeat` (10 s). Headers: `text/event-stream`,
  `Cache-Control: no-store, no-transform`, `X-Accel-Buffering: no`.
- Slow readers: `Publish` never blocks. Each reader has a bounded queue (512); when full, its oldest
  sheddable frame (`output`, `step-progress`, `step-label`, `progress`, `eta`, `downloads`,
  `status`, `cache`) goes; with none to give up, a structural frame cuts the reader off (`retry:
  250`), and its reconnect replays from the ring. A reader that stops reading altogether is ended by
  the write deadline once the socket buffers fill.
- Masking: job events arrive masked (the daemon masks each job's declared secrets as the event is
  appended, `internal/secrets`); the server sends frames as given.

## What the dashboard calls

The page (`web/static/api.js`, `SERVED`) sends a request only to a route in the table above. A call
to any other path is refused in the page itself as `{status: 501, error: "not served by this
daemon"}` without a request, so the screen takes its error path; the server never sees it, and a
direct caller (curl) gets the **404** above. jkd answers 501 itself only for a listed route whose
backend the daemon did not give.

Screens the page still has whose routes jkd does not serve, all answered by that local 501:

| Screen | Routes |
|---|---|
| Console (sessions, episodes, receipts) and the project page's Sessions tab | `GET /api/sessions`, `GET /api/sessions/<id>` |
| Activity | `GET /api/activity` |
| The bell | `GET /api/notices`, `POST /api/notices/seen` |
| Files pane, file viewer, previews | `GET /api/project/dir\|find\|file\|file/raw`, `PUT /api/project/file` |
| New-project wizard and its directory picker | `GET /api/forms/new-project`, `POST /api/projects/preview`, `POST /api/projects`, `GET /api/fs` |

The screens for `/api/host`, `/api/log`, `/api/cache`, `/api/metrics`, `/api/stats`,
`/api/project/flaky`, `/api/project/graph` and `/api/report-token` were removed, with the Admin
rows that read Java engine fields `daemon/status` does not have (worker budget and running JVMs,
backpressure, idle drops, MCP session counts, running apps). Diagnostics render from the wire
`Diagnostic` (`location`, `snippet`) for every pack; the page parses no compiler's message text.

## Java routes not carried over, and why

| Java route(s) | Why |
|---|---|
| `GET /api/engines`, `POST /api/front-door/present\|leaving\|engines\|step-aside`, `/engines/<id>/…` proxy | The Windows/WSL front door (port 8910 role, pairing, relaying). Machine topology, not part of the client contract; if jkd needs it, it belongs in `internal/transport` |
| `GET /api/machine/environments`, `POST …/install\|remove` | WSL distro management on the Windows engine |
| `GET /api/self-update`, `POST …/install\|snooze`, `GET /api/whats-new` | The Java engine's self-update and release notes; jkd's update path is not designed yet |
| `GET /api/host`, `GET /api/doctor` | Windows host notes and `jk doctor` rows: JVM/JDK/Maven checks; a neutral doctor is the CLI's |
| `GET /api/log` | Engine log tail over HTTP; the daemon log stays a file (`daemon/status` `log` names it) |
| `GET /api/fs` | Directory picker for the new-project wizard; a filesystem browse API is a needless exposure |
| `GET /api/cache`, `GET /api/metrics`, `GET /api/stats` | JVM-era storage breakdown (Maven local, Zinc incremental) and the savings ledger; to return as client-contract methods once `internal/cas` and the journal define neutral shapes |
| `GET /api/sessions`, `GET /api/sessions/<id>`, `GET /api/activity`, `GET /api/changes`, `GET /api/notices`, `POST /api/notices/seen` | The session log, change journal and bell: no jkd counterpart yet (the dashboard keeps these screens behind the local 501; see above) |
| `GET /api/project/graph\|dir\|find\|file\|file/raw\|flaky\|outdated\|why\|update`, `PUT /api/project/file`, `POST /api/project/deps`, `GET /api/explain` | Java project model (Maven coordinates, Eclipse JDT classpaths, scopes) and a sandboxed file editor. To return as `project/*` and graph methods on the client contract, language-neutral |
| `GET /api/forms/new-project`, `POST /api/projects/preview`, `POST /api/projects`, `GET /api/templates` | Scaffolding (`new-project-*` family is not modelled yet) |
| `GET /api/report-token`, `GET /report/<token>/<id>/<path>` | JaCoCo coverage HTML serving with HMAC report tokens; coverage is a pack concern now |
| `DELETE /api/history` | Deleting journal runs over HTTP; not in the contract |
| `GET /api/history/artifact` | Replaced by `GET /api/history/{id}/details` |

## Security posture against Java

Equal or stricter everywhere except where noted:

- **Stricter**: Origin/Fetch-Metadata checked on GET too (a page holding a leaked token cannot read
  the stream cross-origin); `Referrer-Policy`, COOP and CORP on every answer; `X-Frame-Options` on
  every answer; unknown query parameters refused on the routes that read query parameters; job ids
  and path segments validated before the backend sees them.
- **Weaker, deliberately**: a request with no epoch header passes the epoch gate (Java refused it
  after bootstrap). It is a consistency check, not access control.
- **Token at rest**: the daemon (`internal/front`) mints the token into
  `<home>/daemon/jkd.http-token` with `transport.WriteOwnerOnly`: 0600 in a 0700 directory on POSIX
  (a loose existing file is tightened); on Windows a protected DACL granting the current user alone
  full access, set before any byte is written. The Windows path is verified by `GOOS=windows go vet`
  only, not run on Windows. `daemon/status` names the file (`http.tokenPath`, `mcp.tokenPath`).
- **Not carried**: Java's report tokens (no coverage serving) and the front door's token relay.
- **Stricter**: the CSP (`static.Policy`) names no other origin for scripts, styles, fonts,
  workers or fetches: every library and the webfont ship in `web/static/vendor/`, so the dashboard
  works offline (Java's `SHELL_POLICY` allowed unpkg and Google Fonts). `'unsafe-eval'` remains for
  Vue's runtime compiler (and the Graphviz preview's WebAssembly), `blob:` workers and
  `'unsafe-inline'` styles for Monaco.
- **Same**: loopback by default (`Listen` refuses a non-loopback host unless asked), no directory
  listings, no disk overlay (the tree is embedded; Java's `web-root`/`web-overlay` are not offered).
