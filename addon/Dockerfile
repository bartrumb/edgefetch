# Multi-arch (`linux/amd64` + `linux/arm64`) Home Assistant OS Add-on Dockerfile:
# Static Go binary + Headless Chromium (`browser-v1`) + Poppler `pdftotext` (`pdf-v1`) on minimal Alpine 3.25.
# Every Chromium subresource socket is forced through EdgeFetch's in-process loopback `SSRFProxy` (`MAP * ~NOTFOUND`).
FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
ARG TARGETARCH
ARG BUILD_VERSION=2.9.34
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
COPY docs/embed.go docs/mcp-tools.json docs/openapi.json ./docs/
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH:-$(go env GOARCH)} go build -trimpath \
      -ldflags="-s -w -X github.com/bartrumb/edgefetch/v2/internal/agent.Version=${BUILD_VERSION}" \
      -o /out/edgefetch ./cmd/edgefetch

FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
LABEL org.opencontainers.image.title="EdgeFetch" \
      org.opencontainers.image.description="Outbound-only Go HTTP/1.1 + SSRF-proxied Headless Chromium + Poppler PDF worker for Cloudflare Hibernating WebSockets" \
      org.opencontainers.image.source="https://github.com/bartrumb/edgefetch" \
      org.opencontainers.image.licenses="MIT" \
      io.modelcontextprotocol.server.name="io.github.bartrumb/edgefetch"

RUN apk add --no-cache \
      ca-certificates \
      chromium \
      chromium-swiftshader \
      font-noto \
      font-wqy-zenhei \
      poppler-utils \
      ttf-freefont \
      tzdata \
    && mkdir -p /tmp /var/cache/fontconfig \
    && chmod 1777 /tmp /var/cache/fontconfig \
    && fc-cache -f

COPY --from=build /out/edgefetch /edgefetch
# The real binary, not /usr/bin/chromium-browser: on Alpine that is a /bin/sh launcher script, and the AppArmor
# profile lets no shell run, so every launch failed with "permission denied" (2.0.0).
ENV EDGEFETCH_CHROME_BIN=/usr/lib/chromium/chromium \
    EDGEFETCH_HA_ADDON=1 \
    GOMEMLIMIT=384MiB \
    HOME=/tmp
ENTRYPOINT ["/edgefetch"]
