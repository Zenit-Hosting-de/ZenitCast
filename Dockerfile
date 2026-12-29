# syntax=docker/dockerfile:1.7

# ZenitCast image: one Go binary with the embedded Angular frontend.
# The image ships no LLM CLIs; operators install them at runtime via the UI
# onto the worker volume (/data/tools).

# Base images are pinned by tag and digest (tag@sha256:...), so a rebuild of the
# same commit uses the same bases. They are written out in the FROM lines (not
# via ARG) so Dependabot can propose new digests (weekly, docker ecosystem in
# .github/dependabot.yml). Keep the Go minor version in step with go.mod and the
# GO_VERSION of the GitHub workflows.

# ---------------------------------------------------------------------------
# Stage 1: frontend build (web/ -> internal/web/dist)
# ---------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM node:24-trixie-slim@sha256:83079001d4ca6bf276035aa1c7b819b9542fc87a858a4fdc52ccc014bbf92143 AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-audit --no-fund
COPY web/ ./
# The Angular project writes its build output to ../internal/web/dist.
RUN mkdir -p /src/internal/web/dist && npm run build

# ---------------------------------------------------------------------------
# Stage 2: Go build with the embedded frontend
# ---------------------------------------------------------------------------
FROM --platform=$BUILDPLATFORM golang:1.26-trixie@sha256:d4ca7b1da911392371dfaa6475e733b7a6426da36ab8d28ccc7b0899c8191cf9 AS build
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
FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0 AS runtime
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
# Package versions follow the Debian release; security updates arrive with a
# rebuild on a fresh base image, so they are deliberately not pinned (DL3008).
# hadolint ignore=DL3008,DL3005
RUN apt-get update \
 && apt-get upgrade -y --no-install-recommends \
 && apt-get install -y --no-install-recommends \
      ca-certificates tini curl git bash nodejs npm tzdata ffmpeg \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd --system --gid 10001 zenitcast \
 && useradd --system --uid 10001 --gid 10001 --home-dir /data/cli-home --no-create-home \
      --shell /usr/sbin/nologin zenitcast \
 && mkdir -p /data/tools/bin /data/cli-home \
 && chown -R 10001:10001 /data

COPY --from=build --chmod=0755 /out/zenitcast /usr/local/bin/zenitcast

ENV ZENITCAST_ROLE=all \
    ZENITCAST_LISTEN_ADDR=:8080 \
    ZENITCAST_DATA_DIR=/data \
    HOME=/data/cli-home \
    PATH=/data/tools/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    TMPDIR=/tmp

# Everything the process writes lives under /data (one volume: runtime data,
# installed CLIs in /data/tools, CLI logins in /data/cli-home) and /tmp. The
# image therefore runs with a read-only root file system, for example
#   docker run --read-only --tmpfs /tmp -v zenitcast-data:/data ...
USER 10001:10001
WORKDIR /data
VOLUME ["/data"]
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
  CMD ["zenitcast", "healthcheck"]

# Without a subcommand the binary runs the role from ZENITCAST_ROLE.
ENTRYPOINT ["/usr/bin/tini", "--", "zenitcast"]
