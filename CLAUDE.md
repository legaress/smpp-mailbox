# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

A lightweight, zero-dependency SMPP 3.4 SMSC (SMS center) simulator with no
third-party Go dependencies. It is a fork of
[ukarim/smscsim](https://github.com/ukarim/smscsim) (upstream is active, not
abandoned) maintained by [@legaress](https://github.com/legaress); see
README.md and CHANGELOG.md for the list of fork-specific changes
(deterministic `FAILED_SUBMITS`, `Listen`/`Serve` split, `DLR_DELAY_MS`,
multi-arch distroless Docker builds, the sent-messages web UI, colored
`log/slog` output).

## Commands

- Build: `go build -o smpp-sandbox ./cmd/smpp-sandbox`
- Run: `./smpp-sandbox` (or `go run ./cmd/smpp-sandbox`) — binds SMPP on `:2775` and
  the web UI on `:12775` by default; prints a Vite-style banner with both
  URLs once bound
- Run all tests: `go test ./...`
- Run a single test: `go test -run TestName ./...` (e.g.
  `go test -run TestFailedSubmitsRejectsEveryOtherSubmit ./...`)
- Verbose test output: `go test -v ./...`
- Race detector: `go test -race ./...`
- Docker build (multi-arch, native cross-compilation via
  `GOOS`/`GOARCH`, no QEMU needed for the Go build itself):
  `docker buildx build --platform linux/amd64,linux/arm64 .`

Env vars recognized by the binary: `SMSC_PORT`, `WEB_PORT`, `FAILED_SUBMITS`,
`DLR_DELAY_MS`, `NO_COLOR` (see README.md for exact semantics; `NO_COLOR`
disables ANSI colors in log output per https://no-color.org).

## Architecture

```
smsc.go, outbox.go, *_test.go     package smppsandbox (module root) — the
                                   importable library: SMPP protocol logic
                                   and the sent-messages log. Has no main
                                   function and no CLI/HTTP concerns.
cmd/smpp-sandbox/main.go, logging.go    package main — env parsing, wiring,
                                   binds both listeners, and the colored
                                   slog.Handler + startup banner. The
                                   logger is only ever used by this one
                                   binary, so it doesn't need its own
                                   internal/ package -- just an extra file
                                   in package main.
internal/web/                      package web — the HTTP UI/API: a real,
                                   self-contained subsystem (routes,
                                   templates, JSON API, its own test
                                   suite), substantial enough to earn its
                                   own package regardless of who imports
                                   it. Imports the root package for
                                   *smppsandbox.Smsc.
```

The root/cmd split exists so the root package is genuinely importable by
other Go code (`import "github.com/legaress/smpp-sandbox"`) — before this split
everything was `package main`, which Go cannot import at all (`... is a
program, not an importable package`), despite doc comments talking about "a
caller embedding `Smsc`". Keep library-worthy logic (SMPP protocol, `Smsc`,
`Outbox`) in the root package.

Whether something besides the entrypoint belongs in `internal/` isn't about
"does only one thing import it" (by that test `internal/web` would qualify
for folding into `cmd/smpp-sandbox` too) -- it's about whether it's substantial
and cohesive enough to be its own subsystem. `web` is; the logger was not
(it existed solely to make `main`'s own output pretty), so it moved back
into `cmd/smpp-sandbox` as a plain file in `package main`.

### `smsc.go` — the SMPP server and protocol implementation

Everything lives on the `Smsc` struct and the unexported
`handleSmppConnection` function:

- `Smsc.Listen`/`Serve`/`Start`: `Start` is the original all-in-one
  entrypoint (bind + accept loop); `Listen` and `Serve` are split out of it
  so a caller (e.g. a test, or `cmd/smpp-sandbox/main.go` itself) can bind a port
  (including an ephemeral one, `"127.0.0.1:0"`) and read back the actual
  bound address from the `net.Listener` before accepting connections.
- `Smsc.Sessions` (`sync.Map` keyed by a random per-connection session id)
  tracks bound SMPP sessions (`Session{SystemID, Conn, ReceiveMo}`), one
  goroutine per connection via `handleSmppConnection`.
- `Smsc.Reset` clears `Outbox`/`submitCount`/`bindCount` and disconnects
  every bound session (each `Session.Conn.Close()`, then removed from
  `Sessions` immediately rather than waiting for its
  `handleSmppConnection` goroutine to notice and clean up on its own) --
  it does *not* touch `FailedSubmits`/`FailedBinds`/`DLRDelay`/
  `EnquireLinkInterval`, since those are plain exported fields a Go
  caller can already set directly; it's about state that accumulates
  over a run, not configuration. `internal/web/web.go`'s
  `apiResetHandler` (`POST /api/reset`) is the non-Go-caller equivalent,
  and *does* also expose those config fields, since an HTTP caller has
  no other way to reach them.
- `handleSmppConnection` is a hand-rolled PDU parser/dispatcher: it reads
  the 16-byte SMPP header, switches on `command_id`, and manually walks
  null-terminated/fixed-offset fields for `submit_sm`/`data_sm` (no
  generic PDU marshaling layer — see the `idxCounter` walk in the
  `SUBMIT_SM`/`DATA_SM` cases, which are separate walks since the two
  PDUs don't share a field layout, just the submission semantics).
  Only `bind_transmitter/receiver/transceiver`, `unbind`, `submit_sm`,
  `data_sm`, `enquire_link`, `enquire_link_resp`, and `deliver_sm_resp`
  are handled; anything else gets a `GENERIC_NACK`.
- `submit_sm` and `data_sm` share one tail (`acceptOrRejectSubmission`):
  both are "submit a message, maybe get a DLR" in everything but wire
  format, so `FailedSubmits`, `Outbox`, and the DLR goroutine all live
  in that one function rather than being duplicated per PDU type. If a
  third submission-shaped PDU ever gets added (`submit_multi`, say),
  it should parse its own fields and then call this too, not reimplement
  the tail.
- The response write at the bottom of the read loop is skipped entirely
  when `respBytes` is `nil` (the `enquire_link_resp`/`deliver_sm_resp`
  cases, which are themselves a reply to something the SMSC sent, so
  nothing needs to go back). Don't "simplify" this by always writing
  `respBytes` -- a nil/empty `Write` is a harmless no-op on a real TCP
  `net.Conn`, but `net.Pipe` (used throughout the tests) blocks on it
  waiting for a reader that isn't coming, which is exactly how
  `TestKeepaliveSendsEnquireLink` caught this the one time it briefly
  regressed.
- `FailedSubmits`/`FailedBinds` rejection is driven by `Smsc.submitCount`/
  `Smsc.bindCount` (both `atomic.Int32`) — deliberately *not* the incoming
  PDU's own `sequence_number`, because real SMPP client libraries don't
  necessarily allocate one sequence number per `submit_sm`/`data_sm`/bind
  call. `submitCount` is shared between `submit_sm` and `data_sm` (one
  counter for "submissions", not one per PDU type) via
  `acceptOrRejectSubmission`. See the doc comment above `rejectThis`
  inside that function (and the symmetric `rejectThisBind` in the bind
  case) for the full rationale before changing this logic.
- `Smsc.EnquireLinkInterval` (default 30s, zero/negative disables) drives
  `runKeepalive`, one goroutine per bound session, started right after a
  successful bind: it periodically writes an SMSC-initiated
  `enquire_link` so a client under test has something to actually
  exercise its own keepalive/reconnect handling against -- without it,
  this `Smsc` only ever *responded* to a client's `enquire_link`, never
  originated one, the same as a real SMSC does to idle sessions.
- A session's connection can get written to from several independent
  goroutines at once: the read loop's own responses, a submit_sm's
  delivery-receipt goroutine, `runKeepalive`, and `SendMoMessage` (called
  from a totally different goroutine, e.g. an HTTP handler). `net.Conn`
  gives no guarantee that concurrent `Write` calls won't interleave
  mid-PDU, so `handleSmppConnection` wraps the raw `net.Conn` in
  `safeConn` (a mutex around `Write`) before storing it in `Session.Conn`
  or using it anywhere else -- every writer goes through that one
  wrapped value, never the raw connection.
- Delivery receipts (DLRs) are sent after `Smsc.DLRDelay` (default 2s) in a
  detached goroutine per `submit_sm` that requested one; the goroutine also
  updates that message's entry in `Smsc.Outbox` (see below) from `pending`
  to its final status.
- MO (mobile-originated) messages, sent via `Smsc.SendMoMessage`, are split
  into multipart `deliver_sm` PDUs using UCS2 coding whenever the message
  exceeds 140 bytes (`toUdhParts`/`toUcs2Coding`), with UDH headers for
  concatenation.
- `submit_sm`'s `short_message`/`data_coding` fields are parsed (leniently
  — a missing/truncated short_message isn't a protocol error) via
  `decodeShortMessage`/`decodeUcs2`, purely to populate the outbox below;
  nothing else in the protocol path needs the decoded text. Two things
  happen before that decode: `stripUdh` drops a leading User Data Header
  when `esm_class`'s UDHI bit (`0x40`) says one is present (otherwise a
  concatenated submit's text starts with a few garbled header bytes), and
  `findTLV` looks for a `message_payload` optional parameter (tag
  `0x0424`) after the mandatory fields and prefers it over
  `short_message` when present -- some client libraries send a long
  message that way instead of UDH-concatenated parts, and it used to
  come through as an empty `Text` in the outbox. `data_sm` reuses both
  helpers too -- it has no `short_message` field at all, so
  `message_payload` is the *only* way its content ever arrives.

There is no abstraction between "PDU bytes" and "protocol logic" — PDU
construction (`headerPDU`, `stringBodyPDU`, `deliverSmPDU`,
`deliveryReceiptPDU`) and parsing are both done by hand with
`encoding/binary` and byte-slice offsets directly inside `smsc.go`. Keep
that in mind when adding new PDU types or fields: there's no schema to
update, just the manual byte layout.

### `outbox.go` — the sent-messages log

`Outbox` is a bounded (500 entries), thread-safe, newest-first log of
`SentMessage` (one per `submit_sm` seen). It's the backing store for the
web UI's "Mailpit for SMS" inbox and for `GET /api/messages` — before this
existed, the only way to see what an SMPP client actually sent was stdout
logs. `Add`/`UpdateDLR`/`List`/`Clear` are the whole API; `List` returns a
snapshot by value (not pointers) so a concurrent `UpdateDLR` can't race a
caller JSON-encoding the result.

### `internal/web/` — the web UI and JSON API

```
web.go               routes, handlers, the Server/Start/Serve wiring.
templates/icons.html a set of {{ define "icon-*" }} partials -- inline
                     SVGs vendored from Tabler Icons (MIT), no icon
                     font/CDN, stroke="currentColor" so they inherit the
                     surrounding element's color and need no extra
                     theming. Parsed into the same template set as
                     app.html, so any page can call {{ template "icon-x" }}.
templates/app.html   the single page shell for the whole UI (see below),
                     parsed once at package init via template.ParseFS
                     into pageTemplates and executed by name
                     (ExecuteTemplate).
static/*.css, *.js  styles/scripts, plus the vendored alpine.min.js
                     build -- all embedded via go:embed and served at
                     /static/ through http.FileServerFS, so nothing is
                     read from disk at runtime and the UI stays fully
                     offline/air-gapped (same reasoning as
                     FAVICON_DATA_URI, which stays an inline Go constant
                     since it's a one-line attribute value, not a page
                     asset).
```

Routes (registered on a local `http.ServeMux`, not `http.DefaultServeMux`):

- `GET /` and `GET /mo` — both serve the exact same page
  (`appPageHandler`/`app.html`); which half of the UI shows initially is
  decided client-side from `location.pathname` (see below), not by the
  server. Keeping both routes (instead of only `/`) means a bookmark or
  a freshly opened `/mo` link still lands on the MO view.
- `GET/DELETE /api/messages` — JSON list / clear, for the UI and for
  scripted tests alike.
- `GET/POST /api/mo` — `GET` returns `{"system_ids": [...]}` (which SMPP
  sessions are bound right now); `POST` sends an MO message. Both the UI
  and scripts use this same endpoint now -- there's no more
  server-rendered `<select>` or form POST+redirect for the MO form (see
  below).
- `POST /api/reset` — `apiResetHandler` applies whichever
  `FailedSubmits`/`FailedBinds`/`DLRDelay`/`EnquireLinkInterval` fields
  the (optional) JSON body sets, then always calls `Smsc.Reset()` and
  echoes the resulting config back. Not used by the web UI itself --
  it's there so a long-lived container (Testcontainers, say) can be
  reused across many independent test cases instead of restarting the
  process per case. See `Smsc.Reset`'s doc comment in `smsc.go` for what
  it clears and what it deliberately leaves alone.
- `GET /static/*` — CSS/JS assets, served straight from the embedded FS.

`app.html` uses `html/template` (not `text/template`) because the inbox
renders attacker-controlled `submit_sm` text — this matters more here
than it would for a page with no user-influenced content. Everything
else is [Alpine.js](https://alpinejs.dev) client-side (the inbox's
live-updating table/filter/pagination/detail view/toast, the MO form's
char counter and submission). Because `x-text` auto-escapes, the
inbox's JS no longer needs its own HTML-escaping helper; `html/template`
only matters for the page shell itself (the `{{ }}` actions in
`app.html`), not for data rendered client-side from `/api/messages`.

### One page, not two: why, and how state is split

Messages and MO used to be two server-rendered pages (`/` and `/mo`).
Switching between them was a real browser navigation, which visibly
showed: a flash, the `<nav>` briefly resizing, and the favicon (a
canvas-drawn badge that only ever existed in that page's memory)
reverting to its default. `app.html` now renders both views into one
document; `static/app.js` registers `Alpine.data('appShell', ...)` on
`<body>`, holding just a `view` ('messages' | 'mo') flag. Nav links keep
real `href`s (so a new-tab/ctrl-click/no-JS fallback still works) but a
plain click calls `go()`, which does `preventDefault()` + flips `view` +
`history.pushState()` -- so the URL and back/forward button still work
as if these were separate pages, without an actual reload ever
happening.

Because the inbox's `<nav>` search box and pager need to read/write the
same `query`/`page` state as the message list below it, and both now
live as siblings under `appShell` rather than one shared component, that
state was promoted from an `Alpine.data()` component to
`Alpine.store('inbox', ...)` (`static/messages.js`) -- stores are
reachable via `$store.inbox.*` from anywhere, regardless of which
`x-data` scope an element happens to sit in. This also means the
store's `refresh()` polling loop, unread count and favicon badge keep
running continuously no matter which view is showing, instead of being
torn down on "navigation" away from the inbox -- the second half of
what fixed the favicon-reverting problem (the first half being that
there's no navigation to tear anything down on at all anymore).
`moApp` (`static/mo.js`) stays an ordinary `Alpine.data()` component on
the MO view's own `<div>`, since nothing outside that view needs its
state. It fetches `GET /api/mo` on an interval to keep its system-ID
`<select>` fresh and `POST`s there directly on submit instead of a form
submission, so sending an MO message no longer reloads anything either.

Read/unread is tracked per browser, not server-side -- `Outbox`/
`SentMessage` have no concept of "seen", and a second viewer's read
state shouldn't affect what a first viewer saw. The `inbox` store keeps
a `readIds` set in `localStorage` (`smpp-sandbox-read-ids`), drives the
Unread stat and the bold-unread-row styling, and feeds `updateFavicon()`,
which writes `(N) ` into `document.title` (base title is just "SMPP
Sandbox") and draws a red badge over the speech-bubble favicon on a
`<canvas>` (`toDataURL` into the `<link id="favicon">`'s `href`) -- both
recomputed on every `refresh()` and every `markRead()`, regardless of
which view is active (see above).

Dark/light theming is an `Alpine.store('theme', ...)` registered in
`static/theme.js` on the `alpine:init` event. The theme toggle button
reads/writes `$store.theme` declaratively instead of an imperative
`onclick` handler. The *first* thing in `theme.js` is still a small
synchronous IIFE (loaded without `defer`) that applies a saved
`data-theme` attribute before first paint -- that part has to stay
imperative and run before Alpine even loads, or switching themes would
flash the wrong one on page load.

Two load-order rules that look like style choices but are load-bearing
(both were real bugs once, caught only by driving a real headless
Chrome over CDP -- static markup/curl inspection looked fine either
way):

- Every page needs at least one element with `x-data` somewhere at or
  above any other Alpine directive (`@click`, `x-show`, `x-if`, ...).
  The vendored Alpine build only initializes subtrees rooted at
  elements matching its internal "root" selectors (`[x-data]` chief
  among them) -- a bare `@click`/`x-if` with no `x-data` ancestor
  anywhere is never walked, with no console error either. `<body
  x-data="appShell()">` is what covers `<nav>` now.
- `theme.js`/`app.js`/`messages.js`/`mo.js` are loaded *without*
  `defer`, and must stay that way. `alpine.min.js` calls
  `Alpine.start()` (which fires `alpine:init`, then walks the DOM)
  essentially as soon as it finishes loading; a deferred copy of one of
  these four files would still be queued behind it in the browser's
  defer list and would miss that event, so the `Alpine.data()`/
  `Alpine.store()` calls registered inside it would never run before
  Alpine needs them.

Below 640px, the messages table reflows into a stack of cards (each
`<tr>` becomes a bordered block, each `<td>` a label/value row) via CSS
alone, driven by a static `data-label` attribute set per `<td>` in
`app.html` -- a plain `<table>` doesn't work at phone width. The
`.stats` row uses CSS Grid (`repeat(auto-fit, minmax(...))`) rather than
flex-wrap so the cards stay evenly sized at any width.

`--accent`/`--warning` in the light theme (`style.css`) are deliberately
darker than the obvious/saturated choice -- the obvious ones measured
3.59:1 and 2.72:1 against WCAG AA's 4.5:1 for the white nav text and the
warning badge/counter text that sit directly on them. If you touch
either token, re-check contrast rather than eyeballing it; the dark
theme's tokens were already comfortably past AA.

Keyboard: `/` focuses the search box (`appShell.onKeydown` in
`app.js`), `Escape` closes the message detail (same handler, delegates
to `Alpine.store('inbox').closeDetail()`). Both view switches (Messages
<-> MO) and the detail open/close move focus to the destination's
heading (`focusView`/`focusHeading`), the same courtesy an SPA router
gives a route change. `focusHeading` in particular has to chain
`Alpine.nextTick(() => requestAnimationFrame(...))`, not just
`nextTick` alone -- the detail `<h2>` lives inside an `x-if`, and
`nextTick`'s callback can still run *before* Alpine has actually
inserted that element, so `querySelector` would find nothing and the
focus call would silently no-op. A target that's always in the DOM
(just `x-show`n, like the view headings) doesn't need the extra
`requestAnimationFrame` hop.

### `cmd/smpp-sandbox/logging.go` — colored structured logging

A small custom `slog.Handler` (`consoleHandler`) used as the process-wide
default logger (set via `setupLogger()` in `main`). Colors by level,
respects `NO_COLOR`, and auto-detects a non-TTY writer (file, `docker
logs`, pipe) to fall back to plain text. `printBanner` prints the
Vite-style "ready" summary once both listeners are confirmed bound.

## Testing notes

- `smsc_test.go` exercises both PDU byte-layout helpers directly (e.g.
  `TestPduHeaderBytes`, `TestDeliverSmPduBytes`) and the full server via a
  real connection against an ephemeral port or a `net.Pipe()` (e.g.
  `TestFailedSubmitsRejectsEveryOtherSubmit`, `TestSubmitSmCapturedInOutbox`,
  `TestFailedBindsRejectsEveryOtherBind`, `TestKeepaliveSendsEnquireLink`,
  `TestDataSmWithMessagePayload`).
  When adding tests that need a live session, bind with
  `smsc.Listen("127.0.0.1:0")`, read the port back from the listener's
  `Addr()`, then call `smsc.Serve(ln)` in a goroutine — don't hardcode
  `:2775`.
- `internal/web/web_test.go` calls the HTTP handlers directly via
  `net/http/httptest`, not through a running server.
- `cmd/smpp-sandbox/logging_test.go` asserts on a `bytes.Buffer` target (never
  a real terminal), so color/level-filtering behavior is checked without
  needing a PTY.
