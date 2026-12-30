# BackupPilot: simple, secure, self-hosted database backups.
#
#   docker build -t backuppilot .
#   docker buildx build --platform linux/amd64,linux/arm64 -t backuppilot .
#
# Follows the Docker Official Images guidelines:
#   - only official base images (node, golang, debian), pinned tags
#   - every download verified: apt repository key by full fingerprint, git sources by
#     pinned commit hash, Go modules by go.sum
#   - tini as PID 1, docker-entrypoint.sh that drops root and supports `docker run ... bash`
#   - build-only tools (gnupg, wget, compilers) never reach the final image

# ---------- 1. web UI (arch-independent output, built on the build host) ----------
FROM --platform=$BUILDPLATFORM node:22-trixie-slim AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/index.html web/tsconfig.json web/vite.config.ts ./
COPY web/public ./public
COPY web/src ./src
RUN npm run build

# ---------- 2. BackupPilot binary (pure Go, static, cross-compiled) ----------
FROM --platform=$BUILDPLATFORM golang:1.27-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
COPY web/embed.go ./web/
COPY --from=web /web/dist ./web/dist
ARG BACKUPPILOT_VERSION=1.0.1
ARG TARGETOS TARGETARCH
RUN set -eux; \
	CGO_ENABLED=0 GOOS="${TARGETOS:-linux}" GOARCH="${TARGETARCH:-$(go env GOARCH)}" \
		go build -buildvcs=false -trimpath -ldflags="-s -w -X main.version=${BACKUPPILOT_VERSION}" -o /out/backuppilot ./cmd/backuppilot

# ---------- 3. MongoDB Database Tools from source (Apache-2.0) ----------
# Built from the pinned upstream commit with the current Go toolchain and patched
# golang.org/x modules, instead of MongoDB's prebuilt packages (which embed an older
# Go runtime). Pure Go build: SCRAM and TLS/X.509 auth supported; Kerberos (GSSAPI) is not.
FROM --platform=$BUILDPLATFORM golang:1.27-trixie AS mongo-tools
ENV MONGO_TOOLS_VERSION=100.20.1
ENV MONGO_TOOLS_COMMIT=99fd6bc7140e31e0287a9b4ef7e03194d834c7f0
ARG TARGETOS TARGETARCH
RUN set -eux; \
	git clone --quiet --depth 1 --branch "$MONGO_TOOLS_VERSION" -c advice.detachedHead=false https://github.com/mongodb/mongo-tools.git /mongo-tools; \
	cd /mongo-tools; \
	[ "$(git rev-parse HEAD)" = "$MONGO_TOOLS_COMMIT" ]; \
	go get golang.org/x/net@v0.65.0 golang.org/x/crypto@v0.62.0 golang.org/x/sys@v0.51.0 golang.org/x/term@v0.49.0 golang.org/x/text@v0.45.0; \
	go mod tidy; \
	go mod vendor; \
	for tool in mongodump mongorestore; do \
		CGO_ENABLED=0 GOOS="${TARGETOS:-linux}" GOARCH="${TARGETARCH:-$(go env GOARCH)}" \
			go build -buildvcs=false -trimpath -ldflags="-s -w -X main.VersionStr=${MONGO_TOOLS_VERSION} -X main.GitCommit=${MONGO_TOOLS_COMMIT}" \
			-o "/out/$tool" "./$tool/main"; \
	done; \
	cp LICENSE.md /out/MONGO-TOOLS-LICENSE.md

# ---------- 4. PGDG apt key, verified by full fingerprint (gnupg stays in this stage) ----------
FROM debian:trixie-slim AS pgdg-key
RUN set -eux; \
	apt-get update; \
	apt-get install -y --no-install-recommends ca-certificates gnupg wget; \
	key='B97B0AFCAA1A47F044F244A07FCC7D46ACCC4CF8'; \
	export GNUPGHOME="$(mktemp -d)"; \
	wget -qO "$GNUPGHOME/pgdg.asc" 'https://www.postgresql.org/media/keys/ACCC4CF8.asc'; \
	gpg --batch --import "$GNUPGHOME/pgdg.asc"; \
	gpg --batch --list-keys --with-colons "$key" | grep -q "^fpr:::::::::$key:"; \
	gpg --batch --export --armor "$key" > /postgres.gpg.asc

# ---------- 5. runtime ----------
FROM debian:trixie-slim

# explicitly set user/group IDs so volumes keep stable ownership across rebuilds
RUN set -eux; \
	groupadd --system --gid 10001 backuppilot; \
	useradd --system --uid 10001 --gid 10001 --home-dir /data --no-create-home --shell /usr/sbin/nologin backuppilot

# PostgreSQL client tools from the official PGDG apt repository (one per major version:
# pg_dump is matched to the server's major version at run time; 14 also covers 9.2-13),
# and the MariaDB client (used for both MySQL and MariaDB) from Debian.
ENV PG_MAJORS="14 15 16 17 18"
COPY --from=pgdg-key /postgres.gpg.asc /usr/local/share/keyrings/postgres.gpg.asc
RUN set -eux; \
	apt-get update; \
	apt-get install -y --no-install-recommends ca-certificates; \
	echo 'deb [ signed-by=/usr/local/share/keyrings/postgres.gpg.asc ] https://apt.postgresql.org/pub/repos/apt trixie-pgdg main' > /etc/apt/sources.list.d/pgdg.list; \
	apt-get update; \
	pkgs='mariadb-client tini tzdata'; \
	for v in $PG_MAJORS; do pkgs="$pkgs postgresql-client-$v"; done; \
	apt-get install -y --no-install-recommends $pkgs; \
	rm -rf /var/lib/apt/lists/*; \
	for v in $PG_MAJORS; do "/usr/lib/postgresql/$v/bin/pg_dump" --version; done; \
	mariadb-dump --version

COPY --from=mongo-tools /out/mongodump /out/mongorestore /usr/local/bin/
COPY --from=mongo-tools /out/MONGO-TOOLS-LICENSE.md /usr/share/doc/mongodb-database-tools/LICENSE.md
COPY --from=build /out/backuppilot /usr/local/bin/backuppilot
COPY docker-entrypoint.sh /usr/local/bin/

RUN set -eux; \
	mkdir -p /data /backups; \
	chown backuppilot:backuppilot /data /backups; \
	chmod 0700 /data; \
	chmod 0750 /backups; \
	mongodump --version; \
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
