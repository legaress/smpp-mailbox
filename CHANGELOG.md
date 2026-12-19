# Changelog

All notable changes to this fork are documented here. Format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

### Added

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

### Changed

- `FAILED_SUBMITS` rejection is now deterministic: it's based on an
  internal count of `submit_sm` PDUs seen (`Smsc.submitCount`), not the
  incoming PDU's own `sequence_number`. Some SMPP client libraries don't
  allocate one sequence number per `submit_sm` call, which could make
  "every even `sequence_number`" never -- or always -- true for a given
  client, independent of how many messages it actually sent.
- Project renamed from `smscsim` to `smpp-mailbox` (repo, Go module path,
  binary, and Docker image), to read as its own project rather than a
  same-named copy of upstream -- see [About this fork](./README.md#about-this-fork).
  Module path is now `github.com/legaress/smpp-mailbox`.
- README updated to reflect this fork of
  [ukarim/smscsim](https://github.com/ukarim/smscsim) (upstream is still
  active).

### Fork notice

This is a fork of [ukarim/smscsim](https://github.com/ukarim/smscsim),
maintained by [@legaress](https://github.com/legaress). See
[LICENSE](./LICENSE) for attribution. Changes from before the fork point
are not repeated here; see upstream's history for those.
