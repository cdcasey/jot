# syntax=docker/dockerfile:1

# The build stage runs natively on the build host and cross-compiles Go for
# TARGETARCH, so multi-arch builds need no emulation. modernc.org/sqlite is pure
# Go, so CGO stays off and the binary is fully static.
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/jot ./cmd/agent
RUN mkdir -p /out/data

# distroless/static ships CA certificates (Anthropic, Discord, watch fetches)
# and tzdata (TZ for the scheduler's cron), and nothing else.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/jot /jot
COPY --from=build --chown=65532:65532 /out/data /data
# config.yaml is read from the working directory; compose bind-mounts it here.
WORKDIR /app
# WEB_ADDR must be a wildcard inside the container: the published port reaches
# the container's eth0, not its loopback. Compose keeps the host side on
# 127.0.0.1, so this does not expose anything on the LAN.
ENV DATABASE_PATH=/data/jot.db \
    WEB_ADDR=0.0.0.0 \
    WEB_PORT=8080
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["/jot", "healthcheck"]
ENTRYPOINT ["/jot"]
