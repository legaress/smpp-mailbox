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

- Build: `go build -o smpp-mailbox ./cmd/smpp-mailbox`
- Run: `./smpp-mailbox` (or `go run ./cmd/smpp-mailbox`) — binds SMPP on `:2775` and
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
smsc.go, outbox.go, *_test.go     package smppmailbox (module root) — the
                                   importable library: SMPP protocol logic
                                   and the sent-messages log. Has no main
                                   function and no CLI/HTTP concerns.
cmd/smpp-mailbox/main.go, logging.go    package main — env parsing, wiring,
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
                                   *smppmailbox.Smsc.
```

The root/cmd split exists so the root package is genuinely importable by
other Go code (`import "github.com/legaress/smpp-mailbox"`) — before this split
everything was `package main`, which Go cannot import at all (`... is a
program, not an importable package`), despite doc comments talking about "a
caller embedding `Smsc`". Keep library-worthy logic (SMPP protocol, `Smsc`,
`Outbox`) in the root package.

Whether something besides the entrypoint belongs in `internal/` isn't about
"does only one thing import it" (by that test `internal/web` would qualify
for folding into `cmd/smpp-mailbox` too) -- it's about whether it's substantial
and cohesive enough to be its own subsystem. `web` is; the logger was not
(it existed solely to make `main`'s own output pretty), so it moved back
into `cmd/smpp-mailbox` as a plain file in `package main`.

### `smsc.go` — the SMPP server and protocol implementation

Everything lives on the `Smsc` struct and the unexported
`handleSmppConnection` function:

- `Smsc.Listen`/`Serve`/`Start`: `Start` is the original all-in-one
  entrypoint (bind + accept loop); `Listen` and `Serve` are split out of it
  so a caller (e.g. a test, or `cmd/smpp-mailbox/main.go` itself) can bind a port
  (including an ephemeral one, `"127.0.0.1:0"`) and read back the actual
  bound address from the `net.Listener` before accepting connections.
- `Smsc.Sessions` (`sync.Map` keyed by a random per-connection session id)
  tracks bound SMPP sessions (`Session{SystemID, Conn, ReceiveMo}`), one
  goroutine per connection via `handleSmppConnection`.
- `handleSmppConnection` is a hand-rolled PDU parser/dispatcher: it reads
  the 16-byte SMPP header, switches on `command_id`, and manually walks
  null-terminated/fixed-offset fields for `submit_sm` (no generic PDU
  marshaling layer — see the `idxCounter` walk in the `SUBMIT_SM` case).
  Only `bind_transmitter/receiver/transceiver`, `unbind`, `submit_sm`,
  `enquire_link`, and `deliver_sm_resp` are handled; anything else gets a
  `GENERIC_NACK`.
- `FailedSubmits` rejection is driven by `Smsc.submitCount`
  (`atomic.Int32`) — deliberately *not* the incoming PDU's own
  `sequence_number`, because real SMPP client libraries don't necessarily
  allocate one sequence number per `submit_sm` call. See the doc comment
  above `rejectThis` for the full rationale before changing this logic.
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
  nothing else in the protocol path needs the decoded text.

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

### `internal/web/web.go` — the web UI and JSON API

Routes (registered on a local `http.ServeMux`, not `http.DefaultServeMux`):

- `GET /` — the sent-messages inbox (auto-polls `/api/messages` every 2s
  client-side; click a row for the full detail; dark mode follows
  `prefers-color-scheme` with a manual toggle persisted in the browser's
  `localStorage`).
- `GET/DELETE /api/messages` — JSON list / clear, for the UI and for
  scripted tests alike.
- `GET/POST /mo` — the MO-send HTML form (moved here from `/`).
- `POST /api/mo` — the same MO send as JSON, for scripting.

Both HTML templates use `html/template` (not `text/template`) because the
inbox renders attacker-controlled `submit_sm` text — this matters more
here than it would for a page with no user-influenced content.

### `cmd/smpp-mailbox/logging.go` — colored structured logging

A small custom `slog.Handler` (`consoleHandler`) used as the process-wide
default logger (set via `setupLogger()` in `main`). Colors by level,
respects `NO_COLOR`, and auto-detects a non-TTY writer (file, `docker
logs`, pipe) to fall back to plain text. `printBanner` prints the
Vite-style "ready" summary once both listeners are confirmed bound.

## Testing notes

- `smsc_test.go` exercises both PDU byte-layout helpers directly (e.g.
  `TestPduHeaderBytes`, `TestDeliverSmPduBytes`) and the full server via a
  real connection against an ephemeral port or a `net.Pipe()` (e.g.
  `TestFailedSubmitsRejectsEveryOtherSubmit`, `TestSubmitSmCapturedInOutbox`).
  When adding tests that need a live session, bind with
  `smsc.Listen("127.0.0.1:0")`, read the port back from the listener's
  `Addr()`, then call `smsc.Serve(ln)` in a goroutine — don't hardcode
  `:2775`.
- `internal/web/web_test.go` calls the HTTP handlers directly via
  `net/http/httptest`, not through a running server.
- `cmd/smpp-mailbox/logging_test.go` asserts on a `bytes.Buffer` target (never
  a real terminal), so color/level-filtering behavior is checked without
  needing a PTY.
