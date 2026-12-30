# syntax=docker/dockerfile:1.7
# BackupPilot — single-container database backup manager.
# Build:  docker build -t backuppilot .
# Multi-arch: docker buildx build --platform linux/amd64,linux/arm64 -t backuppilot .

ARG GO_VERSION=1.26
ARG NODE_VERSION=22

# ---------- 1. web UI ----------
# Build stages run on the build machine's native arch and cross-compile (fast multi-arch builds).
FROM --platform=$BUILDPLATFORM node:${NODE_VERSION}-bookworm-slim AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

# ---------- 2. Go binary (pure Go, CGO disabled, static) ----------
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
COPY --from=web /web/dist ./web/dist
ARG VERSION=1.0.0
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/backuppilot ./cmd/backuppilot

# ---------- 3. runtime with all client tools ----------
FROM debian:bookworm-slim
ARG TARGETARCH
# pg_dump is used in the exact major version of the server; newer clients also
# handle older servers, so 14 covers 9.2–14.
ARG PG_VERSIONS="14 15 16 17 18"
ARG MONGO_TOOLS_VERSION=100.20.1

RUN set -eux; \
    apt-get update; \
    apt-get install -y --no-install-recommends ca-certificates curl gnupg tzdata; \
    install -d /usr/share/keyrings; \
    curl -fsSL https://www.postgresql.org/media/keys/ACCC4CF8.asc | gpg --dearmor -o /usr/share/keyrings/pgdg.gpg; \
    echo "deb [signed-by=/usr/share/keyrings/pgdg.gpg] https://apt.postgresql.org/pub/repos/apt bookworm-pgdg main" > /etc/apt/sources.list.d/pgdg.list; \
    apt-get update; \
    pkgs="mariadb-client"; for v in $PG_VERSIONS; do pkgs="$pkgs postgresql-client-$v"; done; \
    apt-get install -y --no-install-recommends $pkgs; \
    case "$TARGETARCH" in \
      amd64) mt="debian12-x86_64" ;; \
      arm64) mt="ubuntu2204-arm64" ;; \
      *) echo "unsupported arch $TARGETARCH"; exit 1 ;; \
    esac; \
    curl -fsSL -o /tmp/mongo-tools.deb "https://fastdl.mongodb.org/tools/db/mongodb-database-tools-${mt}-${MONGO_TOOLS_VERSION}.deb"; \
    apt-get install -y --no-install-recommends /tmp/mongo-tools.deb; \
    rm -f /tmp/mongo-tools.deb; \
    # trim: we only need dump/restore clients
    rm -f /usr/bin/bsondump /usr/bin/mongoexport /usr/bin/mongoimport /usr/bin/mongofiles /usr/bin/mongostat /usr/bin/mongotop; \
    apt-get purge -y --auto-remove gnupg curl; \
    rm -rf /var/lib/apt/lists/* /usr/share/doc /usr/share/man; \
    useradd --system --uid 10001 --user-group --home-dir /data --shell /usr/sbin/nologin backuppilot; \
    install -d -o backuppilot -g backuppilot -m 0700 /data; \
    install -d -o backuppilot -g backuppilot -m 0750 /backups; \
    for v in $PG_VERSIONS; do /usr/lib/postgresql/$v/bin/pg_dump --version; done; \
    mariadb-dump --version; mongodump --version | head -1

COPY --from=build /out/backuppilot /usr/local/bin/backuppilot

ENV DATA_DIR=/data \
    BACKUP_ROOT=/backups \
    LISTEN_ADDR=:8080 \
    PG_BIN_ROOT=/usr/lib/postgresql \
    TZ=UTC

USER backuppilot
WORKDIR /data
VOLUME ["/data", "/backups"]
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["backuppilot", "healthcheck"]
ENTRYPOINT ["backuppilot"]
CMD ["serve"]

LABEL org.opencontainers.image.title="BackupPilot" \
      org.opencontainers.image.description="Simple, secure, self-hosted backups for PostgreSQL, MySQL, MariaDB and MongoDB to local disk, S3 and GCS" \
      org.opencontainers.image.licenses="MIT"
