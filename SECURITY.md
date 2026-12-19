# Security Policy

## Supported Versions

This project ships a single rolling `main` branch and Docker tag `latest`,
plus tagged releases (`vX.Y.Z`). Only the latest release and `main` are
supported with security fixes.

## Reporting a Vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Instead, use
[GitHub's private vulnerability reporting](https://github.com/legaress/smpp-mailbox/security/advisories/new)
for this repository (Security tab → "Report a vulnerability"). This opens a
private advisory visible only to the maintainer until a fix is ready.

Please include:

- A description of the vulnerability and its potential impact.
- Steps to reproduce it (a minimal SMPP client interaction, if applicable).
- Any suggested mitigation, if you have one.

You can expect an initial response within a few days. Since this is a
simulator intended for local/test use rather than production SMPP
infrastructure, severity will be assessed with that context in mind.

## Scope note

`smpp-mailbox` is a test/simulation tool, not a production SMPP gateway. It is
not designed to be exposed to untrusted networks. If you are running it on
a public-facing host, treat that as your own responsibility rather than a
vulnerability in the project.
