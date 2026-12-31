# BackupPilot: simple, secure, self-hosted database backups.
#
#   docker build -t backuppilot .
#   docker buildx build --platform linux/amd64,linux/arm64 -t backuppilot .
#
# Follows the Docker Official Images guidelines:
#   - only official base images (node, golang, alpine), pinned tags
#   - every download verified: PostgreSQL source by SHA-256, git sources by pinned
#     commit hash, Go modules by go.sum, Alpine packages by apk signatures
#   - tini as PID 1, docker-entrypoint.sh that drops root and supports `docker run ... sh`
#   - build-only tools (compilers, headers, perl) never reach the final image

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
ARG BACKUPPILOT_VERSION=1.1.0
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

# ---------- 4. PostgreSQL 14-16 client tools from official source ----------
# Alpine ships pg_dump 17 and 18 only. Older majors are built from the official
# release tarballs (verified by SHA-256), the same way Docker's postgres:alpine
# image does, so backups and restores keep using the server's own major version.
FROM alpine:3.25 AS pg-legacy
RUN apk add --no-cache build-base linux-headers perl openssl-dev zlib-dev lz4-dev zstd-dev
# version + SHA-256 of postgresql-<version>.tar.bz2 from https://ftp.postgresql.org/pub/source/
ENV PG_LEGACY="14.25:09af980eb3a5d0a8ad7a34b95031b1988bbcd430c87700a62d6234c0ed97ae4c \
	15.20:30e65cbbb771a39b553ed2df7e65622e65647aed55dbc19bd0fe853ff0a08442 \
	16.16:9d5cd8633043b75740d5d59749c6b7365e6aeb53c47098b1a5e80bb18f87881a"
RUN set -eux; \
	for entry in $PG_LEGACY; do \
		ver="${entry%%:*}"; sha="${entry#*:}"; major="${ver%%.*}"; \
		wget -qO /tmp/pg.tar.bz2 "https://ftp.postgresql.org/pub/source/v$ver/postgresql-$ver.tar.bz2"; \
		echo "$sha  /tmp/pg.tar.bz2" | sha256sum -c -; \
		mkdir -p /tmp/pg; tar -xjf /tmp/pg.tar.bz2 -C /tmp/pg --strip-components=1; \
		cd /tmp/pg; \
		zstd=''; [ "$major" -ge 15 ] && zstd='--with-zstd'; \
		./configure --prefix="/usr/lib/postgresql/$major" --without-readline --without-icu \
			--with-openssl --with-lz4 $zstd >/dev/null; \
		for d in src/interfaces/libpq src/bin/pg_dump src/bin/psql; do \
			make -s -j"$(nproc)" -C "$d"; make -s -C "$d" install; \
		done; \
		rm -rf "/usr/lib/postgresql/$major/include" "/usr/lib/postgresql/$major/lib/pkgconfig" /usr/lib/postgresql/$major/lib/*.a; \
		strip "/usr/lib/postgresql/$major/bin/"* "/usr/lib/postgresql/$major/lib/"*.so.*; \
		cp COPYRIGHT /usr/lib/postgresql/COPYRIGHT; \
		cd /; rm -rf /tmp/pg /tmp/pg.tar.bz2; \
	done

# ---------- 5. runtime ----------
FROM alpine:3.25

# pick up security fixes released after the alpine:3.25 base image was published, and
# explicitly set user/group IDs so volumes keep stable ownership across rebuilds
RUN set -eux; \
	apk upgrade --no-cache; \
	addgroup -S -g 10001 backuppilot; \
	adduser -S -D -H -u 10001 -G backuppilot -h /data -s /sbin/nologin backuppilot

# pg_dump is matched to the server's major version at run time (14 also covers 9.2-13).
# 17 and 18 come from Alpine packages, 14-16 from stage 4. MariaDB client (used for
# both MySQL and MariaDB) from Alpine; mariadb-connector-c adds the MySQL 8
# caching_sha2_password / sha256_password auth plugins.
ENV PG_MAJORS="14 15 16 17 18"
RUN set -eux; \
	apk add --no-cache postgresql17-client postgresql18-client mariadb-client mariadb-connector-c \
		ca-certificates tini tzdata su-exec lz4-libs zstd-libs zlib libssl3 libcrypto3; \
	for v in 17 18; do mkdir -p "/usr/lib/postgresql/$v"; ln -s "/usr/libexec/postgresql$v" "/usr/lib/postgresql/$v/bin"; done; \
	mariadb-dump --version
COPY --from=pg-legacy /usr/lib/postgresql/ /usr/lib/postgresql/
RUN set -eux; for v in $PG_MAJORS; do "/usr/lib/postgresql/$v/bin/pg_dump" --version; "/usr/lib/postgresql/$v/bin/pg_restore" --version; done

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
