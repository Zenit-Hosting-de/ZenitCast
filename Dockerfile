# syntax=docker/dockerfile:1.7

# ZenitCast image: one Go binary with the embedded Angular frontend.
# The image ships no LLM CLIs; operators install them at runtime via the UI
# onto the worker volume (/data/tools).

ARG NODE_VERSION=24
ARG GO_VERSION=1.26
ARG DEBIAN_RELEASE=trixie

# ---------------------------------------------------------------------------
# Stage 1: frontend build (web/ -> internal/web/dist)
# ---------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM node:${NODE_VERSION}-${DEBIAN_RELEASE}-slim AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY web/ ./
# The Angular project writes its build output to ../internal/web/dist.
RUN mkdir -p /src/internal/web/dist && npm run build

# ---------------------------------------------------------------------------
# Stage 2: Go build with the embedded frontend
# ---------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-${DEBIAN_RELEASE} AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
ARG COMMIT=unknown
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
COPY --from=web /src/internal/web/dist/ ./internal/web/dist/
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath \
      -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
      -o /out/zenitcast ./cmd/zenitcast

# ---------------------------------------------------------------------------
# Stage 3: runtime
# ---------------------------------------------------------------------------
FROM debian:${DEBIAN_RELEASE}-slim AS runtime
ARG VERSION=dev
ARG COMMIT=unknown

LABEL org.opencontainers.image.title="ZenitCast" \
      org.opencontainers.image.description="Social media posts from your own sources, generated via logged-in agent CLIs, human-approved, published via official platform APIs." \
      org.opencontainers.image.source="https://github.com/Zenit-Hosting-de/ZenitCast" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}"

# Free runtime only: CA certificates, tini, curl, git, bash and Node.js/npm,
# which CLI installers may need. No proprietary software, no LLM CLIs.
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      ca-certificates tini curl git bash nodejs npm tzdata \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd --system --gid 10001 zenitcast \
 && useradd --system --uid 10001 --gid 10001 --home-dir /data/cli-home --no-create-home \
      --shell /usr/sbin/nologin zenitcast \
 && mkdir -p /data/tools/bin /data/cli-home \
 && chown -R 10001:10001 /data

COPY --from=build /out/zenitcast /usr/local/bin/zenitcast

ENV ZENITCAST_ROLE=all \
    ZENITCAST_LISTEN_ADDR=:8080 \
    ZENITCAST_DATA_DIR=/data \
    HOME=/data/cli-home \
    PATH=/data/tools/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    TMPDIR=/tmp

USER 10001:10001
WORKDIR /data
VOLUME ["/data"]
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
  CMD ["zenitcast", "healthcheck"]

# Without a subcommand the binary runs the role from ZENITCAST_ROLE.
ENTRYPOINT ["/usr/bin/tini", "--", "zenitcast"]
