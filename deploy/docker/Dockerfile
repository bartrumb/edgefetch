# Minimal Distroless Dockerfile (~9 MB, `linux/amd64` + `linux/arm64`, zero OS shell).
# Supports `--mode=server` (default), `--mode=agent` (`ghcr.io/bartrumb/edgefetch-agent:lite`), `--mode=hub`,
# and one-shot CLI (`docker run --rm ghcr.io/bartrumb/edgefetch-agent:lite scrape https://example.com`).
FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
ARG TARGETARCH
ARG BUILD_VERSION=2.9.33
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
COPY docs/embed.go docs/mcp-tools.json docs/openapi.json ./docs/
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH:-amd64} go build -trimpath \
      -ldflags="-s -w -X github.com/bartrumb/edgefetch/v2/internal/agent.Version=${BUILD_VERSION}" \
      -o /out/edgefetch ./cmd/edgefetch

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
LABEL org.opencontainers.image.title="EdgeFetch Lite" \
      org.opencontainers.image.description="Minimal 9 MB distroless Go HTTP/1.1 crawler, agent, and self-hosted WebSocket Hub" \
      org.opencontainers.image.source="https://github.com/bartrumb/edgefetch" \
      org.opencontainers.image.licenses="MIT" \
      io.modelcontextprotocol.server.name="io.github.bartrumb/edgefetch"
COPY --from=build /out/edgefetch /edgefetch
USER nonroot:nonroot
ENV GOMEMLIMIT=200MiB
EXPOSE 8080
ENTRYPOINT ["/edgefetch"]
CMD ["--mode=server"]
