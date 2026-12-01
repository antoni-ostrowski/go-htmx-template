# Go + HTMX + templ + PocketBase template

Minimal template for server-rendered Go/HTMX/Templ web apps. PocketBase is
used **as a Go library**: auth, SQLite storage, realtime, files, admin
dashboard, and migrations all live in the same binary next to your
handlers. OpenTelemetry traces + logs via OTLP/HTTP, stderr JSON always on.
Uses [mise](https://mise.jdx.dev/) for tooling.

> **Classic variant:** the pre-PocketBase setup (PostgreSQL + `sqlc` +
> `scs` sessions) lives on the
> [`pg-classic`](https://github.com/antoni-ostrowski/go-web-ref/tree/pg-classic)
> branch. Pick it when you need sustained heavy writes, horizontal
> scale-out, multi-TB data, or Postgres extensions — otherwise this branch
> ships more features with less code.

## Run

Needs nothing external. Data lives in `./pb_data` (SQLite + uploads).

```bash
mise run dev           # hot reload, serves on 127.0.0.1:8080
```

Dashboard (users, data, logs, backups, settings): `http://127.0.0.1:8080/_/`.
Dev boots auto-create a dummy superuser (`admin@admin.com` /
`admin`) when none exists — production (`APP_ENV=production`) never
does; there use `mise run superuser -- you@example.com`.

## Project structure

```text
main.go       slog default + OTel, then PocketBase app.Start
server/       BindAppHooks: OTel span middleware, PB-log forwarder, domains
handlers/     shared Deps + Render/WriteError/Redirect helpers (PB flavored)
handlers/todo org-scoped todos, one package per domain, Register(se, Deps)
handlers/auth email+password on users, pb_auth cookie, orgs + invites
migrations/   EnsureCollections + generated files, compiled in, applied on serve
templates/    layout + pages (todos, dashboard, invites, auth) + components/
static/       css input, vendored htmx, realtime.js bridge, embedded assets
obs/          OTel setup + log handler
integration/  ApiScenario tests against isolated temp SQLite
utils/        shadcn-templ helpers (cn, etc.)
```

New domain = new subpackage with `Register(se, Deps)`, called from
`server.BindAppHooks`. Handlers use `e.App` (`FindRecordsByFilter`,
`Save`, `Delete`) directly, templates take plain view models directly.

## Auth

Email + password on the `users` auth collection (PB hashes + tokens).
Sign-up/sign-in issue a JWT into the readable `pb_auth` cookie and bounce
via `HX-Redirect`/303; sign-out clears it. Requests resolve identity from
the `Authorization` header first (API + realtime clients), then the cookie
(browser pages). Logout is stateless — forgetting the token is the logout.
OAuth2, OTP, MFA, and password reset are available as collection options.

`?next=` bounces post-login (invite links use it): only `/d/...` and
`/invites/...` targets are honored, everything else falls back to `/d/`.

## Orgs + dashboard (`/d/`)

Multi-org with roles `owner/admin/member`. PocketBase has no native orgs,
so these are three base collections with locked API rules — every read and
write goes through `handlers/auth/org.go` helpers (lib-style: `CreateOrg`,
`InviteMember`, `AcceptInvite`, `RequireOrgMember`, ...), never from the
client directly:

```text
organizations  name, createdBy -> users
org_members    organization -> organizations, user -> users, role
org_invites    organization, email, role, token (secret), status,
               expiresAt (48h), inviter -> users, acceptedBy -> users
todos          organization -> organizations, owner (= creator), title, done
```

Routes: `/` is the front door (anon pitch, members bounce to `/d/`),
`/d/` is the org picker + create form, `/d/{orgId}/` home,
`/d/{orgId}/todos|members|invites` the sections. Every page renders
through `DashboardLayout`: top bar names the dashboard, links the org
name to the picker, and shows section nav + user email/role + sign-out.

Invites are link-based and email-bound: `POST /d/{id}/invites` takes an
email + role, the new token invalidates older pending ones for that
email (resend = re-invite, copy the fresh link — MVP shows it in the
invites list, no SMTP wired). `GET /invites/{token}` is one screen:
logged-out visitors get sign-in/create-account bouncing back via
`?next=` (email locked to the invite), logged-in members see an
already-a-member shortcut, wrong-email sessions get a hard block
(sign out first). Accept is login-gated — the token alone never creates
membership without proving the invited address.

Permissions: `member` reads + todos CRUD; `admin` adds invites
(member/admin), cancels, removes non-owners, flips member/admin;
`owner` additionally invites/promotes owners, removes admins, deletes
(none yet — no org delete/transfer UI). Last-owner demote/remove fails.

Realtime on org todo lists reuses `data-realtime-topic="todos/*"`: the
collection API rule only delivers rows whose
`organization.org_members_via_organization.user` includes the caller.

## Realtime

PB streams record events over `/api/realtime` (SSE, governed by the
collection API rules: `owner = @request.auth.id`).
`static/js/realtime.js` (no SDK, ~70 lines) bridges it into htmx: it
collects every `[data-realtime-topic]` on the page, subscribes to them in
one call with the cookie token, and fires a DOM event per record change.
No Redis, no extra process.

To make any list live, three things:

```html
<ul
  id="todo-list"
  hx-get="/d/{orgId}/todos-fragment"
  hx-trigger="pb-todos-changed from:body"
  hx-swap="outerHTML"
  data-realtime-topic="todos/*"
>
  <!-- rows -->
</ul>
```

1. `data-realtime-topic="COLL/*"` (whole collection) or `"COLL/RECORD_ID"`
   (one row) — what to subscribe to.
2. `hx-get` + `hx-trigger="<event> from:body"` — what to refetch when it
   changes. The event name is derived from your own `hx-trigger` (first
   word of the clause carrying `from:`, any order; override with
   `data-realtime-event="..."` when needed).
3. A fragment route returning just the list HTML:

```go
se.Router.GET("/d/{orgId}/todos-fragment", auth.RequireOrgMember()(func(e *core.RequestEvent) error {
    todos, _, err := listTodos(e.App, orgIDFrom(e))
    if err != nil {
        return handlers.WriteError(e, handlers.WriteErrorOpts{Err: err, Code: http.StatusInternalServerError})
    }
    return handlers.Render(e, templates.OrgTodoList(orgIDFrom(e), todos, authorsFrom(e)))
}))
```

Edits from anywhere (your handlers, the dashboard, the API) push an event;
only subscribers passing that collection's rules receive it. Anonymous
pages can subscribe too — they just only get what the rules allow guests
to see.

## UI (htmx)

All client interactivity is htmx, vendored as `static/js/htmax.min.js`
(htmx v4 + htmax build). Fragments over XHR (`hx-post`, `hx-delete`,
`hx-target`, `hx-swap`), full pages on plain navigations, `HX-Redirect`
for post-mutation bounces. No build step, no Node — the file is compiled
into the binary and cache-busted like the CSS.

For the small scripting that remains (confirm dialogs, toggling bits of
DOM), use htmx's own `hx-on:` inline handlers instead of pulling in
Alpine.js — one less dependency for the same job.

## Observability

OTel traces (one span per route, named by pattern) + logs via OTLP/HTTP,
stderr JSON always on. No endpoint set → noop, app runs on stderr logs.
PB system logs are forwarded into the same pipeline; handler logs fan out
from `slog.Default` (set once in `main.go` via `obs.NewLogHandler`): the
server middleware stashes the PB app in the request ctx, so
`slog.InfoContext(ctx, ...)` lands on stderr/OTLP
immediately and in the PB dashboard batched (tagged `via=handlers`, which
the forwarder skips instead of echoing back).

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=   # set to enable
APP_ENV=production             # INFO+ export; otherwise DEBUG+
```

## Database

Collections are the schema. Edit them in the Dashboard during dev
(automigrate writes `migrations/*.go` for you), or run
`go run . migrate create "name"`. Files are compiled into the binary and
applied automatically on `serve` — code and schema ship together.

```bash
mise run superuser -- you@example.com   # dashboard access
```

`pb_data/` is gitignored: never commit it, back it up instead
(Dashboard → Backups, local or S3). Delete it to start dev fresh.

## Deployment

Single binary + `pb_data/` dir on a volume. No Postgres, no Redis.

```bash
mise run build             # minified CSS + ./tmp/app
./tmp/app serve --http=:8080 --dir=/path/to/pb_data
```

Behind a reverse proxy, forward proto/IP headers and allow long-lived SSE
(`read_timeout 360s` for nginx). Set SMTP, rate limits, and the superuser
IP whitelist in Settings before going live.

### Docker

`Dockerfile` (root) mirrors the local build: `debian:trixie` stages
install mise first, then the toolchain via `mise install`, then
`mise run build` — all installs cached with mounts. Runtime is
`debian:trixie-slim` + the single binary.

```bash
docker build -t go-web-ref .
docker run --rm -p 8080:8080 -v ./pb_data:/pb_data go-web-ref
# dashboard: http://127.0.0.1:8080/_/
```

Tailwind via standalone CLI, no Node. Dev CSS is unminified (`mise run css-dev`, watched by air); prod CSS is minified (`mise run css-prod`, runs as part of `mise run build` → `tmp/app`).

Cache-busting is a content hash: `assets.Version` hashes the embedded
`css/app.css` + `js/` at startup, templates emit `/static/...?v=<hash>`,
and `?v=` responses carry `Cache-Control: immutable` (bare URLs get a
short cache). New content → new URL → browsers refetch; unchanged → no
re-request.

Static responses are precompressed once at startup (raw + gzip
BestCompression, `handlers/static/static.go`), so there is no per-request
CPU. Clients sending `Accept-Encoding: gzip` get `Content-Encoding: gzip`;
others get raw. `ETag` equals the content hash and `If-None-Match` → `304`,
with `Vary: Accept-Encoding`.

## Testing

Critical paths only, via PB's ApiScenario harness (real router + hooks,
each scenario on isolated temp SQLite — no Docker).

```bash
mise run test         # full suite
mise run test-race    # with race detector
```

## Tasks

```bash
mise run generate | css-dev | css-prod | dev | build
mise run superuser | migrate
mise run test | test-race | lint | check
```
