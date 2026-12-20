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

ENTRYPOINT ["/app/smpp-sandbox"]
