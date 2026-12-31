# Changelog

All notable changes are documented here. This project follows [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [1.1.0] - 2026-12-31

### Added
- **One-click restore:** every successful backup in History & restore has a Restore button. It restores into the plan's own database, reads the fastest stored copy (local disk first, archive storage classes last) and uses the plan's saved passphrase. The dialog shows exactly what will be overwritten and needs a single confirmation. Restoring into a different database is still available from the run's stored copies.
- API: `GET /api/runs/{id}/quick-restore` (preview) and `POST /api/runs/{id}/quick-restore`.
- **Redis and Valkey** sources (engine `redis`), by host and password, ACL user, or `redis://` / `rediss://` URL:
  - Built-in client, no extra tools in the image: keys are read with `SCAN` + `DUMP` and restored with `RESTORE … REPLACE`, so backups work on managed services where `SYNC`/`--rdb` is blocked and restore over the network.
  - Back up one database number or all of them; restore into the original numbers or one chosen number. TTLs are kept.
  - Restore needs the same or a newer server version. Redis Cluster is not supported yet. The backup is not a point-in-time snapshot (keys changed during the backup may or may not be included).
  - `backuppilot redis-restore` loads a backup without the web UI, reading the stored `.zst`/`.gz`/`.enc` file directly.
- Database schema v2 (applied automatically on start): the sources table accepts the new engine.

## [1.0.2] - 2026-12-30

### Security
- **0 known vulnerabilities** (Docker Scout), down from 62 (2 critical, 5 high) in 1.0.1.
  - The runtime image moved from Debian 13 to **Alpine 3.25**. Alpine has no perl (the source of both criticals), and its `libpq` doesn't depend on Kerberos (the 5 highs).
  - `apk upgrade` at build time picks up fixes released after the base image.
  - `pg_dump`/`pg_restore` 17 and 18 come from Alpine packages. 14.25, 15.20 and 16.16 are built from the official PostgreSQL source, verified by SHA-256, so each server major still gets its own client.

### Changed
- The image has `sh` (BusyBox), not `bash`: use `docker run -it ashishg997/backuppilot sh`.
- The entrypoint drops privileges with `su-exec` instead of `setpriv`.
- Same as 1.0.1: MongoDB tools don't support Kerberos (GSSAPI) authentication.

### Added
- `test/s3server`: our own small S3-compatible server (Go standard library only) for the end-to-end tests, covering PutObject, multipart uploads, GetObject, DeleteObject, ListObjectsV2 and bucket lifecycle rules. It replaces MinIO, whose images are no longer publicly available, and is unit-tested against BackupPilot's real S3 driver.
- Weekly security rebuild workflow: republishes the latest release with current Alpine security updates when any are pending (multi-arch, smoke-tested first).

## [1.0.1] - 2026-12-30

### Security
- Vulnerabilities reduced from 132 (2 critical, 30 high) to 58 (2 critical, 5 high), per Docker Scout:
  - The runtime base moved to **Debian 13 (trixie)**: newer krb5, glibc, OpenSSL, MariaDB client (11.8) and perl.
  - **MongoDB Database Tools are built from source** at the pinned upstream commit with Go 1.27.5 and patched `golang.org/x/net` 0.65 / `golang.org/x/crypto` 0.62. This fixes all Go standard-library and x/net findings in `mongodump`.
  - Build-only tools (`gnupg`, `wget`) no longer ship in the image.
  - The BackupPilot binary is built with Go 1.27.5, and all Go dependencies were upgraded.
- The remaining findings have no fix published by Debian yet. They will be picked up automatically on rebuild.

### Fixed
- MySQL backups in the default "preferred" SSL mode failed against servers with self-signed certificates (the default for MySQL 8). MariaDB client 11.4+ verifies certificates by default; "preferred" mode now uses TLS without requiring a trusted certificate. The "verify" mode still enforces verification.

### Changed
- MongoDB tools no longer support Kerberos (GSSAPI) authentication. SCRAM and TLS/X.509 work as before.
- Docker image follows the Docker Official Images guidelines:
  - `tini` is now PID 1, with a `docker-entrypoint.sh` entrypoint.
  - The container starts as root, fixes ownership of `/data` and `/backups`, then drops to UID 10001. Host bind mounts no longer need a manual `chown`.
  - `docker run <image> bash` works.
  - The PostgreSQL apt key is verified by full fingerprint, and the MongoDB tools source by pinned commit.
- Release automation: GitHub Actions CI (unit + end-to-end tests) and tag-based multi-arch releases.

## [1.0.0] - 2026-12-30

### Added
- **Databases:**
  - PostgreSQL (bundled `pg_dump` 14 to 18, auto-matched to the server version), MySQL, MariaDB, MongoDB.
- **Destinations:**
  - Local disk.
  - Amazon S3 and S3-compatible storage, with storage classes and lifecycle tiering.
  - Google Cloud Storage, with storage classes and lifecycle tiering.
- **Backups:**
  - Streaming pipeline with zstd/gzip compression and optional AES-256-GCM encryption.
  - Schedules: hourly, twice daily, daily, weekly, monthly, yearly or cron.
  - Retention: keep last N, keep N days, or GFS, and it never deletes the newest backup.
- **Restore and download:**
  - Restore and download from the web UI.
  - A self-describing `.manifest.json` per backup.
  - An offline `backuppilot decrypt` command.
- **Configuration:**
  - JSON export and import, passphrase-encrypted when secrets are included.
  - SQLite snapshot download.
- **Notifications:** webhook, Slack and Discord.
- **Security:**
  - Single admin account with Argon2id hashing.
  - Forced password change at first login.
  - Login rate limiting.
  - CSRF protection and a strict Content-Security-Policy.
- **Platforms:** `linux/amd64` and `linux/arm64` images.

[Unreleased]: https://github.com/AshishG999/BackupPilot/compare/v1.1.0...HEAD
[1.1.0]: https://github.com/AshishG999/BackupPilot/compare/v1.0.2...v1.1.0
[1.0.2]: https://github.com/AshishG999/BackupPilot/compare/v1.0.1...v1.0.2
[1.0.1]: https://github.com/AshishG999/BackupPilot/compare/v1.0.0...v1.0.1
[1.0.0]: https://github.com/AshishG999/BackupPilot/releases/tag/v1.0.0
