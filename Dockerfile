# DockRadar images, built from one Dockerfile:
#
#   docker build --target hub   -t dockradar .         # the hub (UI + API), the default
#   docker build --target agent -t dockradar-agent .   # the agent for other Docker hosts
#
# Both are a static Go binary on Debian slim, plus the Docker CLI and compose
# plugin (compose updates run `docker compose`). Build with
# --build-arg VERSION=X.Y.Z to stamp the version.

# ── frontend ────────────────────────────────────────────────────────────────
FROM --platform=$BUILDPLATFORM node:20-alpine AS frontend-build
WORKDIR /app/frontend
COPY frontend/package.json frontend/yarn.lock ./
RUN yarn install --frozen-lockfile
COPY frontend/ ./
RUN yarn build

# ── Go binaries (cross-compiled on the build platform) ──────────────────────
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS go-build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY frontend/*.go frontend/
COPY --from=frontend-build /app/frontend/dist frontend/dist
ENV CGO_ENABLED=0
RUN LDFLAGS="-s -w -X github.com/ankityadavpurson/dockradar/internal/version.Version=${VERSION}" \
    && GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -tags embedfrontend -ldflags "$LDFLAGS" -o /out/dockradar ./cmd/hub \
    && GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "$LDFLAGS" -o /out/dockradar-agent ./cmd/agent

# ── shared runtime: Docker CLI + compose plugin ─────────────────────────────
FROM debian:stable-slim AS runtime
# OCI metadata. Title, description, url, source, licenses, version, created
# and revision come from docker/metadata-action in the pipeline.
LABEL org.opencontainers.image.documentation="https://github.com/ankityadavpurson/dockradar#readme"
LABEL org.opencontainers.image.vendor="Ankit Yadav"
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates curl gnupg \
    && install -m 0755 -d /etc/apt/keyrings \
    && curl -fsSL https://download.docker.com/linux/debian/gpg -o /etc/apt/keyrings/docker.asc \
    && chmod a+r /etc/apt/keyrings/docker.asc \
    && echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/debian $(. /etc/os-release && echo "$VERSION_CODENAME") stable" \
        > /etc/apt/sources.list.d/docker.list \
    && apt-get update \
    && apt-get install -y --no-install-recommends docker-ce-cli docker-compose-plugin \
    && apt-get purge -y gnupg curl \
    && apt-get autoremove -y \
    && rm -rf /var/lib/apt/lists/*

# ── agent ───────────────────────────────────────────────────────────────────
FROM runtime AS agent
COPY --from=go-build /out/dockradar-agent /usr/local/bin/dockradar-agent
# The agent's key (pinned by the hub) and stored compose files live in /data.
ENV AGENT_DATA_DIR=/data
VOLUME /data
ENTRYPOINT ["/usr/local/bin/dockradar-agent"]

# ── hub (default) ───────────────────────────────────────────────────────────
FROM runtime AS hub
COPY --from=go-build /out/dockradar /usr/local/bin/dockradar
# Upgrading from v13: mount the old data folder (./backend/compose_files)
# at /data - it is imported on first start.
ENV DATA_DIR=/data \
    HOST=0.0.0.0 \
    PORT=8086 \
    LOG_FILE=
VOLUME /data
EXPOSE 8086
ENTRYPOINT ["/usr/local/bin/dockradar"]
