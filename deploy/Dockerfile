# fbmon production image (SPEC §2): static Go binary on a small alpine runtime.
# Build from the repo root: docker build -t fbmon:latest -f deploy/Dockerfile .
# Another platform (Raspberry Pi, ADR 007): make image PLATFORM=linux/arm64. Go
# cross-compiles on the build machine; only the runtime's apk step runs as the
# target, so a foreign platform needs binfmt/qemu (qemu-user-static).

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY web ./web
ARG VERSION=dev
ARG TARGETOS=linux
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/fbmon ./cmd/fbmon

FROM alpine:3
# smartmontools: the smart module (M8) calls smartctl.
# zfs: the zfs module runs `zpool status` for pool health (ADR 004).
RUN apk add --no-cache ca-certificates smartmontools zfs
COPY --from=build /out/fbmon /usr/local/bin/fbmon
COPY deploy/fbmon.example.yaml /etc/fbmon/fbmon.example.yaml
ENV FBMON_CONFIG=/config/fbmon.yaml
VOLUME ["/config", "/data"]
EXPOSE 8080
# Reads the same config and env as the server, so a changed listen port still works.
HEALTHCHECK --interval=30s --timeout=6s --start-period=10s \
  CMD ["/usr/local/bin/fbmon", "-healthcheck"]
ENTRYPOINT ["/usr/local/bin/fbmon"]
