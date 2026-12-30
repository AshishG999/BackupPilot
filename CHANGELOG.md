# Changelog

All notable changes are documented here. This project follows [Semantic Versioning](https://semver.org/).

## [Unreleased]

### Changed
- Docker image follows the Docker Official Images guidelines:
  - `tini` is now PID 1, with a `docker-entrypoint.sh` entrypoint.
  - The container starts as root, fixes ownership of `/data` and `/backups`, then drops to UID 10001. Host bind mounts no longer need a manual `chown`.
  - `docker run <image> bash` works.
  - The PostgreSQL apt key is verified by full fingerprint, and the MongoDB tools package by SHA-256.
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

[Unreleased]: https://github.com/AshishG999/BackupPilot/compare/v1.0.0...HEAD
[1.0.0]: https://github.com/AshishG999/BackupPilot/releases/tag/v1.0.0
