# Changelog

All notable changes to this fork are documented here. Format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

### Added

- `docker-publish.yml` now also syncs `README.md` (and a short
  description) to the Docker Hub repository page via
  `peter-evans/dockerhub-description`, since that page reads its own
  separate "Description"/"Full description" fields -- not the
  `docker/metadata-action` OCI labels baked into the image itself,
  which Docker Hub's page doesn't read at all. "Categories" has no
  API/Action equivalent (Docker Hub's own public OpenAPI spec lists it
  read-only), so that one still needs to be set by hand, once, on the
  repo's Docker Hub page.
- `release.yml`: pushing a `v*.*.*` tag now also cross-compiles
  `cmd/smpp-sandbox` for linux/darwin/windows × amd64/arm64 (5
  combinations, all CGO-free, same reasoning as the Dockerfile's
  native cross-compilation) and attaches the binaries plus a
  `checksums.txt` to a GitHub Release via `gh release create`, for
  anyone who wants a binary without Docker or a Go toolchain. Kept as
  its own workflow file rather than a job in `docker-publish.yml` so
  either one can fail/be re-run independently.
- `Smsc.Reset()` and `POST /api/reset`: clears the outbox, the
  `FailedSubmits`/`FailedBinds` parity counters, and disconnects every
  bound SMPP session. The HTTP endpoint also accepts an optional JSON
  body to update `FailedSubmits`/`FailedBinds`/`DLRDelay`/
  `EnquireLinkInterval` before resetting (and echoes the resulting
  config back) -- the point is letting one long-lived instance (e.g. a
  single Testcontainers container reused across a whole CI run) serve
  many independent test cases cleanly, instead of needing a fresh
  process/container per test case just to get a clean slate.
- `message_payload` optional parameter support on `submit_sm`: when
  present, its content lands in `Outbox`/the UI instead of an empty
  `Text` (previously only `short_message` was read; some SMPP client
  libraries send a long message via `message_payload` instead of
  UDH-concatenated parts).
- `FAILED_BINDS` env var / `Smsc.FailedBinds` field: the `FAILED_SUBMITS`
  idea applied to bind requests -- every other one (counted internally,
  same reasoning as `FAILED_SUBMITS`/`Smsc.submitCount`) gets rejected
  with `ESME_RBINDFAIL`, for testing a client's own bind-failure/retry
  handling, which nothing previously exercised.
- `ENQUIRE_LINK_INTERVAL_MS` env var / `Smsc.EnquireLinkInterval` field
  (default 30s): a bound session now gets a periodic SMSC-initiated
  `enquire_link`, the same way a real SMSC keeps idle sessions alive --
  previously this `Smsc` only ever responded to a client's own
  `enquire_link`, never originated one, so nothing could exercise a
  client's keepalive/reconnect handling against it either.
- `data_sm`/`data_sm_resp` support: `submit_sm`'s leaner sibling that
  some client libraries use instead (its content always arrives via the
  `message_payload` optional parameter, since it has no
  `short_message` field at all). Shares `submit_sm`'s
  `FailedSubmits`/`Outbox`/DLR handling via a new `acceptOrRejectSubmission`
  helper rather than duplicating it.

### Fixed

- A `submit_sm` with its UDHI `esm_class` bit set (a concatenated-part
  indicator) now has its leading User Data Header stripped before the
  outbox text is decoded, instead of showing a few garbled header bytes
  in front of the actual message -- a limitation the README had called
  out but never fixed.
- The response write at the bottom of the connection's read loop is now
  skipped when nothing set a response (`deliver_sm_resp`, and the new
  `enquire_link_resp` case): it was unconditionally writing a nil/empty
  byte slice, a harmless no-op over real TCP but one that surfaced as an
  actual deadlock once a test (`TestKeepaliveSendsEnquireLink`) finally
  sent an `enquire_link_resp` through a `net.Pipe()`-backed connection,
  which blocks a zero-length `Write` waiting for a reader that was never
  coming.
- `Session.Conn` is now wrapped in a mutex-guarded `safeConn` before
  being stored or used anywhere: a session's connection can get written
  to concurrently from several goroutines (the read loop's own
  responses, a DLR goroutine, the new keepalive goroutine, and
  `SendMoMessage` from a caller's own goroutine), and `net.Conn` doesn't
  guarantee concurrent `Write`s won't interleave mid-PDU. Verified with
  `go test -race -count=10`.
- `docker-publish.yml` watched `push: branches: [master]`, but this
  repo's default branch is `main` (renamed a while back) -- the
  workflow never actually ran on a push to `main`, only on a `v*.*.*`
  tag push, so the `latest` Docker tag could have been sitting on
  whatever it last built from `master`, long before this fork's current
  history. Now watches `main`.

### Changed

- All GitHub Actions bumped to their latest major version with an
  actual floating major tag (`actions/checkout` v5→v7, `actions/setup-go`
  v5→v7, `golangci-lint-action` v6→v9, `docker/setup-qemu-action`/
  `setup-buildx-action`/`login-action` v3→v4,
  `docker/metadata-action` v5→v6, `docker/build-push-action` v6→v7).
  `golangci-lint-action` v10.0.0 exists but (as of this writing) has no
  `v10` major tag yet, so the CI run on the PR introducing this change
  caught `@v10` failing to resolve at all -- `@v9` is the newest one
  that actually has a floating alias, consistent with every other
  action here.
  `golangci-lint-action` v7 dropped golangci-lint v1 support, so
  `.golangci.yml` was migrated to the v2 config format in the same
  change: added `version: "2"`, and moved `gofmt`/`goimports` from
  `linters.enable` to a new `formatters.enable` section (both required
  by the v2 schema -- the rest of the file's defaults are unaffected,
  `gosimple` just merged into `staticcheck` upstream).
- Ran `golangci-lint run` for real (v2.16.0) once it was actually
  installed, instead of only checking the config schema against docs,
  and fixed everything it found: `apiMoHandler`'s three unchecked
  `json.Encode` calls and `appPageHandler`'s unchecked
  `ExecuteTemplate` now log on error, same as `apiMessagesHandler`
  already did (factored into a shared `writeJSON` helper); two Yoda
  conditions (`"true" == os.Getenv(...)`) in `main.go`; three
  capitalized `SendMoMessage` error strings (Go convention: lowercase
  unless starting with an exported name/acronym); import grouping in
  three files (`goimports`). `.golangci.yml` also gained two narrow,
  commented `exclude-functions`/path exclusions (`(net.Conn).Close`/
  `(net.Listener).Close`, and `errcheck` on `_test.go` files) for
  deferred-cleanup and throwaway-test-socket patterns that aren't
  worth forcing a `_ = …` just to silence.

## [0.1.0] - 2026-12-20

> [!NOTE]
> First tagged release under this fork's current module path
> (`github.com/legaress/smpp-sandbox`). Earlier `0.1.0`/`0.1.1` git tags
> predate the fork's renames and were cut under a different module
> path -- they don't resolve correctly via `go get` for this module and
> are superseded by this one.

### Added

- Accessibility and performance pass on the web UI, driven by an
  industry-standards review rather than a visual re-check:
  - `--accent`/`--warning` (light theme) darkened from `#3585f7`/
    `#c99400` to `#2969c9`/`#8f6900` -- the originals measured 3.59:1
    (nav text) and 2.72:1 (the "DLR pending" badge/counter text)
    against WCAG AA's 4.5:1 for normal text; the dark theme's own
    tokens already cleared 6-7.7:1 and were left alone.
  - Keyboard shortcuts: `/` focuses the search box (from anywhere
    that isn't itself a text field), `Escape` closes the message
    detail view -- the same two most inbox-style tools (Mailpit,
    Gmail, GitHub...) support.
  - Focus moves to the new view's/detail's heading on every view
    switch (Messages/MO, list/detail), the same way an SPA router
    would on a route change, so a screen-reader/keyboard user gets
    some signal the content under them changed.
  - The toast now has `role="status" aria-live="polite"`; the theme
    toggle has a real `aria-label` (previously only a dynamic
    `title`, which screen readers don't reliably announce).
  - `@media (prefers-reduced-motion: reduce)` collapses every
    transition/animation to ~0, instead of ignoring that OS-level
    preference.
  - The three `setInterval` polling loops (messages, the "time ago"
    clock, MO's system-ID list) pause via the Page Visibility API
    while the tab is hidden, instead of running forever regardless.
- `.golangci.yml` + a `lint` job in CI (`golangci-lint-action`, which
  fetches its own binary in CI rather than needing a local install).
- `TestAppPageRenders`: a template-rendering smoke test for `app.html`.
  It only catches a broken Go template, not a runtime/Alpine bug --
  there's no Go dependency available to drive a real browser without
  giving up the "zero third-party Go dependencies" this project is
  built on, so that class of bug (several of which this session found)
  still needs a manual check against a live browser.
- GoDoc comments on the root package's exported API (`Smsc`, `Session`,
  `TLV`, `NewSmsc`, `BoundSystemIds`, `SendMoMessage`, `Outbox`,
  `NewOutbox`, `Add`, `Clear`), plus a package-level doc comment with a
  copy-pasteable embedding example -- this package is meant to be
  imported by other Go test suites, and had no docs at all for that.
- A "Using it in tests" section in the README: embedding the package
  directly in a Go test (the intended use -- see the package doc
  comment above), and a Testcontainers-go example against the
  published image for non-Go test suites.

- `Smsc.Listen`/`Smsc.Serve`, split out of `Smsc.Start`, so a caller (a
  test, say) can bind an ephemeral port and read back which one it got
  before accepting connections. `Start` is unchanged, now implemented in
  terms of the two new methods.
- `DLR_DELAY_MS` env var / `Smsc.DLRDelay` field, to configure the delay
  before a requested delivery receipt is sent (default 2000ms, same as
  before this existed).
- Multi-arch Docker images (`linux/amd64` + `linux/arm64`), built with
  Go's native cross-compilation and published via GitHub Actions.
- CI: a `test` workflow (build/vet/test) required on every pull request.
- Open-source governance basics: `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`
  (Contributor Covenant), `SECURITY.md`, issue and pull request templates,
  branch protection on `main`.
- `CLAUDE.md` documenting build/test commands and architecture for AI
  coding assistants.
- Web UI now uses [Alpine.js](https://alpinejs.dev) (vendored and served
  from the binary via `go:embed`, not a CDN) for reactive client-side
  state, replacing hand-rolled DOM string building. The sent-messages
  inbox gained a stats row (total/delivered/pending/issues), redesigned
  status badges, a live-updating "time ago" clock, row/detail-dialog
  transitions, a toast on clear, and clearer section headings; the MO
  form gained a live character counter and grouped fields for better
  visual hierarchy.
- `internal/web`'s HTML/CSS/JS moved out of Go string constants into
  real files (`templates/*.html`, `static/*.css`, `static/*.js`),
  embedded via `go:embed` and parsed/served from there -- easier to
  edit than markup-in-Go-strings, with no runtime disk dependency.
- Icons (`templates/icons.html`, no icon font/CDN) now come from
  [Tabler Icons](https://github.com/tabler/tabler-icons) (MIT), vendored
  inline as `{{ define "icon-*" }}` partials -- same 24x24/stroke-2
  convention as the hand-drawn set they replace, just from a much larger,
  more consistent source. `stroke="currentColor"` still means they pick
  up theme colors for free.
- Mailpit-inspired inbox overhaul: search and pagination (20/page) moved
  into the `<nav>` bar itself instead of a toolbar row; clicking a
  message now swaps the list for an in-place detail view with a "back to
  inbox" link, instead of a `<dialog>` modal; messages track read/unread
  per browser (`localStorage`, since the outbox itself has no concept of
  "seen"), shown as an Unread stat, bold rows for unread, an unread count
  in the tab title (`(N) smpp-sandbox — ...`), and a red badge drawn onto
  the favicon via `<canvas>`.
- General density pass across both pages, closer to a dev tool (Mailpit,
  e.g.) than a marketing page: smaller `#container`/nav padding, the MO
  form's two bordered sections collapsed into one 3-column row
  (System ID / Sender / Recipient) plus a 3-row textarea, dropping its
  vertical height substantially.
- Theming is now an `Alpine.store('theme', ...)`, so the toggle button
  reacts declaratively instead of an imperative `onclick` handler; the
  stats row uses CSS Grid instead of flex-wrap; below 640px the
  sent-messages table reflows into a stack of cards instead of
  overflowing sideways.
- `/static/*` responses now send `Cache-Control: no-store`, so a
  rebuilt binary's assets can't get served stale from a prior run's
  browser cache (go:embed files all carry a zero mtime).

- Messages and MO are now one single-page app instead of two separate
  server-rendered pages. Switching between them used to be a real
  browser navigation -- visibly flashing, briefly resizing the `<nav>`,
  and reverting the canvas-drawn favicon badge to its default -- now
  it's an `Alpine.data('appShell', ...)` view flag with
  `history.pushState` keeping `/` and `/mo` working for
  bookmarks/back-forward without an actual reload. Sending an MO
  message now posts to `GET/POST /api/mo` directly (`GET` returns the
  bound system IDs, `POST` sends) instead of a form submission that
  redirected back to a freshly rendered `/mo`.
- Inbox state (`messages`, search `query`, pagination) moved from an
  `Alpine.data()` component to `Alpine.store('inbox', ...)`, since the
  nav's search box/pager and the message list now live as siblings
  under the single page's shell rather than one shared component;
  stores are reachable via `$store.inbox.*` from anywhere regardless of
  `x-data` nesting. It also means the unread/favicon-badge logic keeps
  running continuously no matter which view is showing.
- Browser tab title is now just "SMPP Sandbox" (optionally prefixed
  with an unread count, e.g. "(3) SMPP Sandbox"), not
  "smpp-sandbox — sent messages" / "— send MO".

### Fixed

- Switching between the Messages and MO views still visibly resized
  `<nav>` below 760px: `.nav-center` (the search box/pager) was hidden
  with `x-show` (`display: none`) on the MO view, which let `<nav>`
  wrap to a second line on the Messages view but not on MO, changing
  its height right when the view switched. Fixed by hiding it with
  `visibility: hidden` instead, so it always keeps its layout space
  (and wraps, or doesn't, identically) regardless of which view is
  showing. Verified at a real 600px width via CDP: nav height and link
  font-size now both come out identical (98px / 12px) in either view.
- The theme toggle button did nothing: `<nav>` had no `x-data` anywhere
  on it or an ancestor, and Alpine (in the vendored build) only
  initializes directives under elements matching specific "root"
  selectors (`[x-data]` chief among them) -- a bare `@click`/`x-if`
  with no `x-data` root is never walked at all, silently. Fixed by
  giving `<nav>` its own `x-data="{}"`. Verified against a real,
  CDP-driven headless Chrome, not just markup inspection.
- `messagesApp`/`moApp` are now registered via `Alpine.data()` on
  `alpine:init`, and `messages.js`/`mo.js` dropped the `defer`
  attribute: alpine.min.js calls `Alpine.start()` (which fires
  `alpine:init` then walks the DOM) as soon as it finishes loading, so
  a *deferred* copy of these files was still queued behind it and
  missed the event, leaving `x-data="messagesApp()"` to fail with
  "messagesApp is not defined". `theme.js` was already safe (never
  deferred); these two just hadn't followed the same rule.

### Changed

- `FAILED_SUBMITS` rejection is now deterministic: it's based on an
  internal count of `submit_sm` PDUs seen (`Smsc.submitCount`), not the
  incoming PDU's own `sequence_number`. Some SMPP client libraries don't
  allocate one sequence number per `submit_sm` call, which could make
  "every even `sequence_number`" never -- or always -- true for a given
  client, independent of how many messages it actually sent.
- Project renamed from `smscsim` to `smpp-sandbox` (repo, Go module path,
  binary, and Docker image), to read as its own project rather than a
  same-named copy of upstream -- see [About this fork](./README.md#about-this-fork).
  Module path is now `github.com/legaress/smpp-sandbox`.
- README updated to reflect this fork of
  [ukarim/smscsim](https://github.com/ukarim/smscsim) (upstream is still
  active).

### Fork notice

This is a fork of [ukarim/smscsim](https://github.com/ukarim/smscsim),
maintained by [@legaress](https://github.com/legaress). See
[LICENSE](./LICENSE) for attribution. Changes from before the fork point
are not repeated here; see upstream's history for those.
