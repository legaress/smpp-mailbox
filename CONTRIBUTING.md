# Contributing to smpp-mailbox

Thanks for considering a contribution! This project is a small,
zero-dependency SMPP simulator, and keeping it small and dependency-free is
part of its value, so please keep that in mind when proposing changes.

## Before you start

For anything beyond a trivial fix (typos, small bugs), please open an issue
first to discuss the change. This avoids spending effort on a PR that
doesn't fit the project's scope.

This is a fork of [ukarim/smscsim](https://github.com/ukarim/smscsim).
Fixes and improvements that are generic (not specific to this fork's
additions) are welcome here, and may also be proposed upstream.

## Development

```
go build       # build the binary
go vet ./...   # static checks
go test ./...  # run the test suite
```

No third-party Go dependencies are used; please don't introduce any without
discussing it in an issue first.

## Making a change

1. Fork the repository and create a branch from `main`.
2. Make your change, with tests covering new behavior where practical.
3. Make sure `go build ./...`, `go vet ./...`, and `go test ./...` all pass.
4. Open a pull request against `main` describing what changed and why.

All pull requests run through CI (build, vet, test) before they can be
merged.

## Reporting bugs

Open a GitHub issue with:

- What you expected to happen vs. what happened.
- Steps to reproduce (an SMPP PDU trace or client snippet helps a lot).
- Your environment (OS, Go version if building from source, or the Docker
  image tag).

## Reporting security issues

Please don't open a public issue for security vulnerabilities. See
[SECURITY.md](./SECURITY.md).

## Code of conduct

This project follows the [Code of Conduct](./CODE_OF_CONDUCT.md). By
participating, you're expected to uphold it.
