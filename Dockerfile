# syntax=docker/dockerfile:1
# --platform=$BUILDPLATFORM pins this stage to the host's own
# architecture regardless of which platform buildx is building for, so
# `go build` below runs the NATIVE Go toolchain instead of an
# arm64/whatever one under QEMU emulation. TARGETOS/TARGETARCH are
# buildx's own per-target build args -- Go's compiler cross-compiles to
# them natively (GOOS/GOARCH), no emulation involved for the build itself.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine3.25 AS build

ARG TARGETOS
ARG TARGETARCH

WORKDIR /app

COPY . /app

# CGO_ENABLED=0: this project has no cgo dependencies (checked: smsc.go/
# main.go/web.go only import stdlib), and cross-compiling cgo would need a
# target-arch C toolchain, which this image doesn't have.
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -o /app/smpp-sandbox ./cmd/smpp-sandbox

##########################################

# distroless/static instead of alpine: no shell, no package manager, no
# apk CVEs to track -- just the binary plus what it actually needs
# (ca-certificates, /etc/passwd, and /usr/share/zoneinfo, all already
# present in this image, so nothing has to be copied over from the build
# stage). :nonroot runs as uid/gid 65532 instead of root.
#
# No --platform here on purpose: buildx defaults an unpinned FROM to
# $TARGETPLATFORM, so this final stage is still the real target arch
# (arm64, say) -- it just never runs any code during the build (COPY
# only), so there's nothing to emulate either way.
FROM gcr.io/distroless/static-debian13:nonroot

COPY --from=build /app/smpp-sandbox /app/smpp-sandbox

EXPOSE 2775 12775

# dev.dozzle.icon / io.artifacthub.package.logo-url: there's no single OCI-
# standard "icon" annotation, so both conventions get the same data URI --
# an envelope + broadcast-waves SVG (not the web UI's FAVICON_DATA_URI,
# which stays a plain speech-bubble emoji for the browser tab; this one is
# only for tools that list/display the image itself, e.g. Dozzle's sidebar
# or an Artifact Hub card).
LABEL dev.dozzle.icon="data:image/svg+xml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNiAyMiIgZmlsbD0ibm9uZSIgc3Ryb2tlPSIjMjk2OWM5IiBzdHJva2Utd2lkdGg9IjEuOCIgc3Ryb2tlLWxpbmVjYXA9InJvdW5kIiBzdHJva2UtbGluZWpvaW49InJvdW5kIj4KICA8IS0tIGVudmVsb3BlIChUYWJsZXIgIm1haWwiIGljb24sIHNocnVuay9zaGlmdGVkKSAtLT4KICA8ZyB0cmFuc2Zvcm09InRyYW5zbGF0ZSgtMiwyLjUpIHNjYWxlKDAuODQpIj4KICAgIDxwYXRoIGQ9Ik0zIDdhMiAyIDAgMCAxIDIgLTJoMTRhMiAyIDAgMCAxIDIgMnYxMGEyIDIgMCAwIDEgLTIgMmgtMTRhMiAyIDAgMCAxIC0yIC0ydi0xMHoiLz4KICAgIDxwYXRoIGQ9Ik0zIDdsOSA2bDkgLTYiLz4KICA8L2c+CiAgPCEtLSBicm9hZGNhc3Qgd2F2ZXMgKFRhYmxlciAicnNzIiBpY29uLCBzaHJ1bmsgaW50byB0b3AtcmlnaHQgY29ybmVyKSAtLT4KICA8ZyB0cmFuc2Zvcm09InRyYW5zbGF0ZSg4LjUsLTIuNSkgc2NhbGUoMC41NSkiPgogICAgPHBhdGggZD0iTTQgNGExNiAxNiAwIDAgMSAxNiAxNiIvPgogICAgPHBhdGggZD0iTTQgMTFhOSA5IDAgMCAxIDkgOSIvPgogICAgPGNpcmNsZSBjeD0iNSIgY3k9IjE5IiByPSIxLjMiIGZpbGw9IiMyOTY5YzkiIHN0cm9rZT0ibm9uZSIvPgogIDwvZz4KPC9zdmc+Cg==" \
      io.artifacthub.package.logo-url="data:image/svg+xml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNiAyMiIgZmlsbD0ibm9uZSIgc3Ryb2tlPSIjMjk2OWM5IiBzdHJva2Utd2lkdGg9IjEuOCIgc3Ryb2tlLWxpbmVjYXA9InJvdW5kIiBzdHJva2UtbGluZWpvaW49InJvdW5kIj4KICA8IS0tIGVudmVsb3BlIChUYWJsZXIgIm1haWwiIGljb24sIHNocnVuay9zaGlmdGVkKSAtLT4KICA8ZyB0cmFuc2Zvcm09InRyYW5zbGF0ZSgtMiwyLjUpIHNjYWxlKDAuODQpIj4KICAgIDxwYXRoIGQ9Ik0zIDdhMiAyIDAgMCAxIDIgLTJoMTRhMiAyIDAgMCAxIDIgMnYxMGEyIDIgMCAwIDEgLTIgMmgtMTRhMiAyIDAgMCAxIC0yIC0ydi0xMHoiLz4KICAgIDxwYXRoIGQ9Ik0zIDdsOSA2bDkgLTYiLz4KICA8L2c+CiAgPCEtLSBicm9hZGNhc3Qgd2F2ZXMgKFRhYmxlciAicnNzIiBpY29uLCBzaHJ1bmsgaW50byB0b3AtcmlnaHQgY29ybmVyKSAtLT4KICA8ZyB0cmFuc2Zvcm09InRyYW5zbGF0ZSg4LjUsLTIuNSkgc2NhbGUoMC41NSkiPgogICAgPHBhdGggZD0iTTQgNGExNiAxNiAwIDAgMSAxNiAxNiIvPgogICAgPHBhdGggZD0iTTQgMTFhOSA5IDAgMCAxIDkgOSIvPgogICAgPGNpcmNsZSBjeD0iNSIgY3k9IjE5IiByPSIxLjMiIGZpbGw9IiMyOTY5YzkiIHN0cm9rZT0ibm9uZSIvPgogIDwvZz4KPC9zdmc+Cg=="

# Exec form, not shell form: distroless/static has no shell to parse a
# string command. Calls the binary's own "healthcheck" subcommand (see
# cmd/smpp-sandbox/healthcheck.go) instead of curl/wget, which this image
# also doesn't have -- it does a real SMPP enquire_link round trip plus an
# HTTP GET against the web UI, not just a TCP connect.
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD ["/app/smpp-sandbox", "healthcheck"]

ENTRYPOINT ["/app/smpp-sandbox"]
