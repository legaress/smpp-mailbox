# smscsim

[![Test](https://github.com/legaress/smscsim/actions/workflows/test.yml/badge.svg)](https://github.com/legaress/smscsim/actions/workflows/test.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](./LICENSE)

Lightweight, zero-dependency SMPP 3.4 SMSC (SMS center) simulator for
developing and testing SMPP clients without a real carrier connection --
with a built-in web UI to inspect every message sent and received. A fork
of [ukarim/smscsim](https://github.com/ukarim/smscsim) -- see
[History and attribution](#history-and-attribution) below for the backstory.

## Table of contents

- [What's different in this fork](#whats-different-in-this-fork)
- [Usage](#usage)
- [Features](#features)
- [Limitations](#limitations)
- [Configuration](#configuration)
- [Development](#development)
- [Contributing](#contributing)
- [History and attribution](#history-and-attribution)
- [License](#license)

## What's different in this fork

- **`Listen`/`Serve`**, split out of `Start`, so a caller (a test, say) can
  bind an ephemeral port and read back which one it got before accepting
  connections -- `Start` itself is unchanged, now implemented in terms of
  the two new methods.
- **`FAILED_SUBMITS` is now deterministic.** Upstream rejects a `submit_sm`
  whose incoming `sequence_number` is even -- but a real SMPP client
  library doesn't necessarily draw one sequence number per `submit_sm`
  call (some allocate a PDU object to unmarshal each incoming response
  into, from the *same* global counter as outgoing PDUs), so "every even
  `sequence_number`" can end up never -- or always -- true for a given
  client, independent of how many messages it actually sent. This fork
  counts `submit_sm` PDUs internally instead and rejects every other one,
  regardless of what the client does with its own sequence numbers.
- **`DLR_DELAY_MS`** (env var) / `Smsc.DLRDelay` (Go field): configurable
  delay before a requested delivery receipt is sent, default 2000ms
  (same as upstream's hardcoded value) if unset.
- **Multi-arch Docker images** (`linux/amd64` + `linux/arm64`), built with
  Go's native cross-compilation (no QEMU emulation needed for the Go
  build itself) on a minimal, non-root
  [distroless](https://github.com/GoogleContainerTools/distroless) base,
  and published automatically via GitHub Actions on every tag.
- **A web UI for sent messages**, like [Mailpit](https://mailpit.axllent.org/)
  but for SMS: every `submit_sm` a client sends is now captured and shown
  at `http://localhost:12775` (auto-refreshing), with sender/recipient,
  decoded text, and delivery status. Previously the only way to see what
  a client actually sent was the server's own stdout logs. Also exposed
  as JSON at `GET /api/messages` for scripted assertions in tests. The MO
  (send-a-fake-inbound-SMS) form moved to `/mo`, and is now also available
  as `POST /api/mo` for scripting.

See [CHANGELOG.md](./CHANGELOG.md) for details as they land.

## Usage

### Docker

```
docker run -p 2775:2775 -p 12775:12775 legaress/smscsim
```

The image runs as a non-root user and has no shell (distroless base), so
`docker exec -it ... sh` won't work -- use `docker logs` for diagnostics.

### From source

Requires Go 1.27 or newer.

```
go build -o smscsim ./cmd/smscsim
./smscsim
```

Either way, point your SMPP client at `localhost:2775`.

## Features

### Sent messages ("Mailpit for SMS")

Open `http://localhost:12775` to see every `submit_sm` an SMPP client has
sent to this simulator -- sender, recipient, decoded text, and delivery
status (`SENT` / `DLR PENDING` / `DELIVERED` / `UNDELIVERABLE` / `REJECTED`).
The page polls and updates itself every 2 seconds, new rows are
highlighted briefly as they arrive, and a "Clear" button resets the list.
Click a row for the full message detail. The filter box matches sender,
recipient, system ID, or text, client-side. The theme follows your OS's
light/dark preference, with a manual toggle in the nav bar. The same data
is available as JSON:

```
GET /api/messages      # list, newest first
DELETE /api/messages   # clear
```

Only the last 500 messages are kept (oldest dropped first) -- this is an
in-memory dev tool, not a message store.

### Delivery reports (DLR)

If requested by a `submit_sm` packet, a delivery receipt is returned after
a configurable delay (see [`DLR_DELAY_MS`](#configuration)) with a message
state of `DELIVERED` (or `UNDELIVERABLE` if [`FAILED_SUBMITS`](#configuration)
rejected that message). Reflected in the sent-messages view above as the
message's status changes from `DLR PENDING` to its final state.

### MO messages

Mobile-originated messages (from `smsc` to the SMPP client) can be sent
using the web page at `http://localhost:12775/mo`, or by scripting
`POST /api/mo` with a JSON body of `{"sender","recipient","message","system_id"}`.
The MO message is delivered to the selected bound SMPP session using a
`deliver_sm` PDU, and is split into multiple concatenated parts if it's
too long for a single PDU.

## Limitations

- Implements only a small subset of the SMPP 3.4 specification, and
  supports only the following PDUs:
  - `bind_transmitter`, `bind_receiver`, `bind_transceiver`
  - `unbind`
  - `submit_sm`
  - `enquire_link`
  - `deliver_sm_resp`
- Does not perform PDU validation.
- The sent-messages text decoding handles GSM-default and UCS2 coding,
  but doesn't strip a UDH (used for concatenated parts), so a long
  message's parts show a few garbled leading characters each.
- Intended for local development and testing, not for exposure to
  untrusted networks -- see [SECURITY.md](./SECURITY.md).

## Configuration

Environment variables:

| Variable         | Default | Description |
|------------------|---------|-------------|
| `SMSC_PORT`      | `2775`  | SMPP server port. |
| `WEB_PORT`       | `12775` | Web UI port (for sending MO messages). |
| `FAILED_SUBMITS` | unset   | If `true`, every other `submit_sm` (counted internally, see [What's different in this fork](#whats-different-in-this-fork)) gets a `submit_sm_resp` with `command_status` set to `0x00000008` (System Error). The other half, if they requested a delivery receipt, gets a DLR with `UNDELIVERABLE` message state instead of `DELIVERED`. |
| `DLR_DELAY_MS`   | `2000`  | Delay, in milliseconds, before a requested delivery receipt is sent. (Fork addition.) |

## Development

```
go build ./...       # build
go vet ./...          # static checks
go test ./...         # run the test suite
go test -run <Name> ./...   # run a single test
```

CI runs build, vet, and test on every pull request against `main`.

## Contributing

Issues and pull requests are welcome -- see [CONTRIBUTING.md](./CONTRIBUTING.md)
for how to propose a change, and [CODE_OF_CONDUCT.md](./CODE_OF_CONDUCT.md)
for the community standards that apply. Security issues should be reported
privately -- see [SECURITY.md](./SECURITY.md).

## History and attribution

This project started as a fork of [ukarim/smscsim](https://github.com/ukarim/smscsim),
now maintained by [@legaress](https://github.com/legaress). Upstream is
still active (not abandoned) as of this writing; some of the changes here
may get proposed back as PRs over time -- see [CHANGELOG.md](./CHANGELOG.md)
for the full list of what's changed since the fork point. The original
design and implementation are ukarim's; see [LICENSE](./LICENSE) for the
full (MIT) attribution, which is kept regardless of how far this fork
diverges.

## License

MIT -- see [LICENSE](./LICENSE).
