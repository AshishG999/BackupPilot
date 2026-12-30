# BackupPilot: simple, secure, self-hosted database backups.
#
#   docker build -t backuppilot .
#   docker buildx build --platform linux/amd64,linux/arm64 -t backuppilot .
#
# Follows the Docker Official Images guidelines:
#   - only official base images (node, golang, debian), pinned tags
#   - every download verified: apt repos by full-fingerprint keys, other files by
#     embedded SHA-256 checksums
#   - tini as PID 1, docker-entrypoint.sh that drops root and supports `docker run ... bash`

# ---------- 1. web UI (built on the build host, arch-independent output) ----------
FROM --platform=$BUILDPLATFORM node:22-bookworm-slim AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/index.html web/tsconfig.json web/vite.config.ts ./
COPY web/public ./public
COPY web/src ./src
RUN npm run build

# ---------- 2. Go binary (pure Go, CGO disabled; cross-compiled for the target arch) ----------
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
COPY web/embed.go ./web/
COPY --from=web /web/dist ./web/dist
ARG BACKUPPILOT_VERSION=1.0.0
ARG TARGETOS TARGETARCH
RUN set -eux; \
	CGO_ENABLED=0 GOOS="${TARGETOS:-linux}" GOARCH="${TARGETARCH:-$(go env GOARCH)}" \
		go build -trimpath -ldflags="-s -w -X main.version=${BACKUPPILOT_VERSION}" -o /out/backuppilot ./cmd/backuppilot; \
	/out/backuppilot version 2>/dev/null || true

# ---------- 3. runtime ----------
FROM debian:bookworm-slim

# explicitly set user/group IDs so volumes keep stable ownership across rebuilds
RUN set -eux; \
	groupadd --system --gid 10001 backuppilot; \
	useradd --system --uid 10001 --gid 10001 --home-dir /data --no-create-home --shell /usr/sbin/nologin backuppilot

RUN set -eux; \
	apt-get update; \
	apt-get install -y --no-install-recommends ca-certificates gnupg tini tzdata wget; \
	rm -rf /var/lib/apt/lists/*

# PostgreSQL client tools from the official PGDG apt repository (one per major version:
# pg_dump is matched to the server's major version at run time; 14 also covers 9.2-13).
# Key: "PostgreSQL Debian Repository" https://www.postgresql.org/download/linux/debian/
ENV PG_MAJORS="14 15 16 17 18"
RUN set -eux; \
	key='B97B0AFCAA1A47F044F244A07FCC7D46ACCC4CF8'; \
	export GNUPGHOME="$(mktemp -d)"; \
	mkdir -p /usr/local/share/keyrings; \
	wget -O "$GNUPGHOME/pgdg.asc" 'https://www.postgresql.org/media/keys/ACCC4CF8.asc'; \
	gpg --batch --import "$GNUPGHOME/pgdg.asc"; \
	gpg --batch --list-keys --with-colons "$key" | grep -q "^fpr:::::::::$key:"; \
	gpg --batch --export --armor "$key" > /usr/local/share/keyrings/postgres.gpg.asc; \
	gpgconf --kill all; \
	rm -rf "$GNUPGHOME"; \
	echo 'deb [ signed-by=/usr/local/share/keyrings/postgres.gpg.asc ] https://apt.postgresql.org/pub/repos/apt bookworm-pgdg main' > /etc/apt/sources.list.d/pgdg.list; \
	apt-get update; \
	pkgs='mariadb-client'; \
	for v in $PG_MAJORS; do pkgs="$pkgs postgresql-client-$v"; done; \
	apt-get install -y --no-install-recommends $pkgs; \
	rm -rf /var/lib/apt/lists/*; \
	for v in $PG_MAJORS; do "/usr/lib/postgresql/$v/bin/pg_dump" --version; done; \
	mariadb-dump --version

# MongoDB Database Tools (mongodump / mongorestore), Apache-2.0.
# MongoDB signs these packages, but the signing key (D4E45C292A5C94962F0D10E13132835C1D925D5B)
# is not published on keys.openpgp.org, keyserver.ubuntu.com or pgp.mongodb.com, so the
# download is verified with the SHA-256 published in https://downloads.mongodb.org/tools/db/release.json
ENV MONGO_TOOLS_VERSION=100.20.1
RUN set -eux; \
	arch="$(dpkg --print-architecture)"; \
	case "$arch" in \
		amd64) dist='debian12-x86_64'; sha256='3659cc8f0a39b551e079dd86624bd1b9422a32333bcc9f1efd8c2f5eaa83dc91' ;; \
		arm64) dist='ubuntu2204-arm64'; sha256='15c027489e7dfbc1259921aa584a3d69c2fe96897fd3e0b88d065265e4a7b577' ;; \
		*) echo >&2 "error: unsupported architecture: $arch"; exit 1 ;; \
	esac; \
	wget -O /tmp/mongodb-database-tools.deb "https://fastdl.mongodb.org/tools/db/mongodb-database-tools-${dist}-${MONGO_TOOLS_VERSION}.deb"; \
	echo "$sha256 */tmp/mongodb-database-tools.deb" | sha256sum --strict --check -; \
	apt-get update; \
	apt-get install -y --no-install-recommends /tmp/mongodb-database-tools.deb; \
	rm -rf /var/lib/apt/lists/* /tmp/mongodb-database-tools.deb; \
	cd /usr/bin; rm -f bsondump mongoexport mongofiles mongoimport mongostat mongotop; \
	mongodump --version; \
	mongorestore --version

COPY --from=build /out/backuppilot /usr/local/bin/backuppilot
COPY docker-entrypoint.sh /usr/local/bin/

RUN set -eux; \
	mkdir -p /data /backups; \
	chown backuppilot:backuppilot /data /backups; \
	chmod 0700 /data; \
	chmod 0750 /backups; \
	backuppilot version

ENV DATA_DIR=/data \
	BACKUP_ROOT=/backups \
	LISTEN_ADDR=:8080 \
	PG_BIN_ROOT=/usr/lib/postgresql \
	TZ=UTC

VOLUME ["/data", "/backups"]
WORKDIR /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD ["backuppilot", "healthcheck"]
STOPSIGNAL SIGTERM
ENTRYPOINT ["tini", "--", "docker-entrypoint.sh"]
CMD ["backuppilot"]
