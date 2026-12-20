# smpp-sandbox

[![Test](https://github.com/legaress/smpp-sandbox/actions/workflows/test.yml/badge.svg)](https://github.com/legaress/smpp-sandbox/actions/workflows/test.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](./LICENSE)
[![Go](https://img.shields.io/badge/go-1.27%2B-00ADD8?logo=go&logoColor=white)](./go.mod)

Lightweight, zero-dependency SMPP 3.4 SMSC (SMS center) simulator for
developing and testing SMPP clients without a real carrier connection --
with a built-in web UI to inspect every message sent and received. A fork
of [ukarim/smscsim](https://github.com/ukarim/smscsim) -- see
[About this fork](#about-this-fork) below for the backstory.

## Quick start

```sh
docker run -p 2775:2775 -p 12775:12775 legaress/smpp-sandbox
```

or from source (Go 1.27+):

```sh
go build -o smpp-sandbox ./cmd/smpp-sandbox && ./smpp-sandbox
```

or grab a prebuilt binary (Linux/macOS/Windows, amd64/arm64) from the
[Releases page](https://github.com/legaress/smpp-sandbox/releases) --
no Docker or Go toolchain needed.

Point your SMPP client at `localhost:2775`, then open
`http://localhost:12775` to watch messages arrive.

![Sent messages view: a live feed of submit_sm/data_sm traffic with per-message delivery status](./docs/screenshot-inbox.png)

## Table of contents

- [Features](#features)
- [Using it in tests](#using-it-in-tests)
- [Limitations](#limitations)
- [Configuration](#configuration)
- [Development](#development)
- [Contributing](#contributing)
- [About this fork](#about-this-fork)
- [License](#license)

## Features

### Sent messages ("Mailpit for SMS")

Open `http://localhost:12775` to see every `submit_sm`/`data_sm` an
SMPP client has sent to this simulator -- sender, recipient, decoded text, and delivery
status (`SENT` / `DLR PENDING` / `DELIVERED` / `UNDELIVERABLE` / `REJECTED`).
The page polls and updates itself every 2 seconds, new rows are
highlighted briefly as they arrive, and a "Clear" button resets the list.
Click a row for the full message detail. The filter box matches sender,
recipient, system ID, or text, client-side. The theme follows your OS's
light/dark preference, with a manual toggle in the nav bar. The same data
is available as JSON:

```http
GET /api/messages      # list, newest first
DELETE /api/messages   # clear
```

> [!TIP]
> Only the last 500 messages are kept (oldest dropped first) -- this is
> an in-memory dev tool, not a message store.

### Delivery reports (DLR)

If requested by a `submit_sm` packet, a delivery receipt is returned after
a configurable delay (see [`DLR_DELAY_MS`](#configuration)) with a message
state of `DELIVERED` (or `UNDELIVERABLE` if [`FAILED_SUBMITS`](#configuration)
rejected that message). Reflected in the sent-messages view above as the
message's status changes from `DLR PENDING` to its final state.

### MO messages

Mobile-originated messages (from `smsc` to the SMPP client) can be sent
using the web page at `http://localhost:12775/mo`, or scripted directly:

```http
GET /api/mo    # {"system_ids": [...]} -- which SMPP sessions are bound right now
POST /api/mo   # {"sender","recipient","message","system_id"} -- send one
```

The MO message is delivered to the selected bound SMPP session using a
`deliver_sm` PDU, and is split into multiple concatenated parts if it's
too long for a single PDU.

![Send MO message view: a form to simulate a handset SMS delivered to a bound SMPP session](./docs/screenshot-mo.png)

## Using it in tests

### As a Go library

The root package (`go get github.com/legaress/smpp-sandbox`) is built
for exactly this: no process to manage, no port to guess, no polling
for readiness -- bind an ephemeral port, serve in a goroutine, and
assert directly against `Outbox`:

```go
import smppsandbox "github.com/legaress/smpp-sandbox"

func TestMyClient(t *testing.T) {
	smsc := smppsandbox.NewSmsc(false)
	ln, err := smsc.Listen("127.0.0.1:0") // OS-assigned ephemeral port
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go smsc.Serve(ln)

	// point your SMPP client under test at ln.Addr().String(), send a
	// submit_sm, then:
	msgs := smsc.Outbox.List()
	// assert on msgs[0].Text, .Source, .Dest, .DlrStatus, ...

	// or simulate the network delivering an inbound MO to it:
	err = smsc.SendMoMessage("15551234567", "2000", "hello", "your-system-id")
}
```

See the [package docs](https://pkg.go.dev/github.com/legaress/smpp-sandbox)
for the full API (`Smsc`, `Outbox`, `SentMessage`).

### With Testcontainers, for non-Go test suites

If your test suite isn't Go, you can't import the package above, but
you can still run the real thing as an isolated, disposable container --
the published multi-arch image (`legaress/smpp-sandbox`) needs no
dedicated Testcontainers module, just its two exposed ports
(`2775` SMPP, `12775` web/API) and a "listening port" wait strategy.
In Go (other languages' Testcontainers ports -- Python, Node, Java,
.NET, ... -- follow the same image/ports/wait-strategy shape):

```go
import (
	"context"
	"testing"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

func TestAgainstSmppSandbox(t *testing.T) {
	ctx := context.Background()
	ctr, err := testcontainers.Run(ctx, "legaress/smpp-sandbox",
		testcontainers.WithExposedPorts("2775/tcp", "12775/tcp"),
		testcontainers.WithWaitStrategy(wait.ForListeningPort("2775/tcp")),
	)
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}

	host, _ := ctr.Host(ctx)
	smppPort, _ := ctr.MappedPort(ctx, "2775/tcp")
	// point your SMPP client under test at host:smppPort.Port()

	webPort, _ := ctr.MappedPort(ctx, "12775/tcp")
	// GET http://host:webPort.Port()/api/messages to assert on what it sent,
	// or POST http://host:webPort.Port()/api/mo to simulate an inbound MO
}
```

### Reusing one instance across test cases

Starting a container (or an `Smsc`) per test case is simple but slow at
scale. `POST /api/reset` clears everything that accumulates over time --
the sent-messages outbox, the `FAILED_SUBMITS`/`FAILED_BINDS` parity
counters, and every currently bound SMPP session (each one gets
disconnected) -- so one long-lived instance can serve many independent
test cases cleanly. An optional JSON body also changes behavior before
resetting, without restarting the process:

```http
POST /api/reset
{"failed_submits": true, "failed_binds": false, "dlr_delay_ms": 10, "enquire_link_interval_ms": 0}
```

Every field is optional; an absent field leaves that setting as it was,
and an empty (or absent) body just resets state. The response echoes
the resulting config:

```json
{"ok": true, "failed_submits": true, "failed_binds": false, "dlr_delay_ms": 10, "enquire_link_interval_ms": 0}
```

A Go caller embedding `Smsc` directly can call `smsc.Reset()` the same
way, or just set the exported `FailedSubmits`/`FailedBinds`/`DLRDelay`/
`EnquireLinkInterval` fields itself -- `/api/reset` exists for everyone
else, who can't do that from outside the process.

## Limitations

- Implements only a small subset of the SMPP 3.4 specification, and
  supports only the following PDUs:
  - `bind_transmitter`, `bind_receiver`, `bind_transceiver`
  - `unbind`
  - `submit_sm` and `data_sm` (both accept a `message_payload` optional
    parameter -- `data_sm`'s content always arrives that way, since it
    has no `short_message` field at all)
  - `enquire_link` (bidirectional -- see [`ENQUIRE_LINK_INTERVAL_MS`](#configuration))
  - `deliver_sm_resp`
  - `submit_multi`, `query_sm`, `cancel_sm`, and `replace_sm` are not
    implemented and get a `generic_nack`.
- Does not perform PDU validation (field lengths, encodings, etc. --
  the mandatory fields it doesn't otherwise need are mostly ignored
  rather than checked).

> [!WARNING]
> This is a local development and testing tool, not a hardened SMPP
> gateway. Don't expose it to untrusted networks -- see
> [SECURITY.md](./SECURITY.md).

## Configuration

Environment variables:

| Variable         | Default | Description |
|------------------|---------|-------------|
| `SMSC_PORT`      | `2775`  | SMPP server port. |
| `WEB_PORT`       | `12775` | Web UI port. |
| `FAILED_SUBMITS` | unset   | If `true`, every other `submit_sm` (counted internally -- see [About this fork](#about-this-fork)) gets a `submit_sm_resp` with `command_status` set to `0x00000008` (System Error). The other half, if they requested a delivery receipt, gets a DLR with `UNDELIVERABLE` message state instead of `DELIVERED`. |
| `FAILED_BINDS`   | unset   | If `true`, every other bind request (counted internally, same reasoning as `FAILED_SUBMITS`) gets a bind response with `command_status` set to `0x0000000D` (`ESME_RBINDFAIL`) instead of succeeding -- for testing a client's own bind-failure/retry handling. |
| `DLR_DELAY_MS`   | `2000`  | Delay, in milliseconds, before a requested delivery receipt is sent. |
| `ENQUIRE_LINK_INTERVAL_MS` | `30000` | How often a bound session gets an SMSC-initiated `enquire_link`, simulating a real SMSC's keepalive. `0` or negative disables it. |
| `NO_COLOR`       | unset   | If set (to anything), disables ANSI colors in console log output. See [no-color.org](https://no-color.org). |

## Development

```sh
go build ./...             # build
go vet ./...                # static checks
go test ./...               # run the test suite
go test -run <Name> ./...   # run a single test
go test -race ./...         # with the race detector
```

CI runs build, vet, and test on every pull request against `main`.
Pushing a `v*.*.*` tag publishes a multi-arch Docker image and, in a
separate workflow, cross-compiled binaries for Linux/macOS/Windows
(amd64/arm64) attached to a GitHub Release with `sha256sum` checksums.

## Contributing

Issues and pull requests are welcome -- see [CONTRIBUTING.md](./CONTRIBUTING.md)
for how to propose a change, and [CODE_OF_CONDUCT.md](./CODE_OF_CONDUCT.md)
for the community standards that apply. Security issues should be reported
privately -- see [SECURITY.md](./SECURITY.md).

## About this fork

This project started as a fork of [ukarim/smscsim](https://github.com/ukarim/smscsim),
now maintained by [@legaress](https://github.com/legaress). Upstream is
still active (not abandoned) as of this writing. The original design and
implementation are ukarim's; see [LICENSE](./LICENSE) for the full (MIT)
attribution, which is kept regardless of how far this fork diverges.

What's changed since the fork point (full detail in
[CHANGELOG.md](./CHANGELOG.md)):

- `Listen`/`Serve` split out of `Start`, so a caller (a test, say) can bind
  an ephemeral port and read back which one it got before accepting
  connections.
- `FAILED_SUBMITS` rejection is now deterministic: it counts `submit_sm`
  PDUs internally instead of relying on the incoming PDU's own
  `sequence_number`, which isn't reliable across real SMPP client
  libraries.
- `DLR_DELAY_MS`, to configure the delivery-receipt delay.
- Multi-arch (`linux/amd64`/`linux/arm64`) Docker images, built natively
  (no QEMU) on a minimal, non-root
  [distroless](https://github.com/GoogleContainerTools/distroless) base,
  published via GitHub Actions on every tag.
- The sent-messages web UI and its JSON API (see [Features](#features)).
- Protocol fidelity: `data_sm` support, `message_payload` on both
  `submit_sm` and `data_sm`, UDH stripped before decoding a
  concatenated submission's text, `FAILED_BINDS` (the `FAILED_SUBMITS`
  idea applied to binds), and a bidirectional `enquire_link` keepalive
  (`ENQUIRE_LINK_INTERVAL_MS`) -- see [Limitations](#limitations) and
  [Configuration](#configuration).

Some of these may get proposed back upstream as PRs over time.

## License

MIT -- see [LICENSE](./LICENSE).
