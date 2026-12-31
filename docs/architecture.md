# BackupPilot — Architecture & Tech-Stack Decisions

## Tech stack (and why)

| Layer | Choice | Why this, not the alternatives |
|---|---|---|
| Backend | **Go 1.27**, `net/http` + `chi` | Compiles to one static binary (~7.5 MiB idle RAM in our test vs ~178 MiB for Databasus, or a JVM). First-class AWS/GCS SDKs. `io.Pipe` streaming without buffering. Memory-safe. |
| State | **SQLite (WAL)** via `modernc.org/sqlite` (pure Go, `CGO_ENABLED=0`) | No second database container (PG Back Web / Databasus trap). One file, trivially backed up and exported. A single writer connection avoids `SQLITE_BUSY`. |
| Scheduler | `robfig/cron/v3` in-process | Presets map to cron; custom cron supported; timezone via `TZ`. |
| Crypto | stdlib AES-256-GCM, `x/crypto/argon2` | Audited primitives only; no custom ciphers. |
| Compression | `klauspost/compress` (zstd, gzip) | zstd ≈ gzip -9 ratio at several times the speed. |
| Frontend | **React 19 + TypeScript + Vite + Tailwind v4**, embedded with `go:embed` | One process, no Nginx/Node at runtime. ~109 KB gzipped JS. Strict CSP compatible (no inline scripts). |
| Image | `alpine:3.25` + `postgresql17/18-client` and `mariadb-client` (Alpine packages), `pg_dump` 14–16 built from checksum-verified PostgreSQL source, MongoDB Database Tools 100.x built from source with current Go | Official base, signed packages; no perl or Kerberos in the image; 0 known CVEs at release. amd64 + arm64. Non-root uid 10001. |

## Data model (SQLite)

`users`, `sessions` (sha256 of token), `sources` (config JSON + `secret_enc`), `destinations` (config JSON + `secret_enc`), `plans` (+ `plan_destinations` N:M, `secret_enc` for the passphrase), `runs` (status, versions, size, sha256, log), `artifacts` (one per run × destination, used by retention, download and restore), `settings` (key fingerprint, encrypted notification settings), `schema_migrations`.

## Backup pipeline

```
pg_dump/mariadb-dump/mongodump (stdout)
   └─► raw byte counter ─► zstd|gzip ─► [AES-256-GCM stream] ─► SHA-256 + progress ─► fan-out
                                                                                        ├─► io.Pipe ─► S3 multipart (32 MiB parts × 2)
                                                                                        ├─► io.Pipe ─► GCS resumable writer
                                                                                        └─► io.Pipe ─► local file.partial → rename
```
- A failing destination is dropped from the fan-out; the others keep going (**partial** status).
- If the dump fails, all pipes are closed with the error, so S3 aborts the multipart upload, GCS cancels, and local removes the `.partial` file.
- Watchdogs: the plan timeout (context) and a stall detector (no bytes for `STALL_TIMEOUT`) kill the dump process group.
- After success: size check per destination, manifest sidecar upload, retention per destination, then notification.

## Plan (as executed)

1. ✅ Competitor research and break-point analysis → `docs/competitor-analysis.md`
2. ✅ Backend: config, crypto, SQLite schema and migrations, auth (first boot, forced change, throttling, CSRF)
3. ✅ Engines with version detection and Docker-networking hints; storage drivers with lifecycle merge
4. ✅ Streaming runner, retention (keep-N / days / GFS, newest-always-kept), restore, download
5. ✅ Scheduler, notifications, JSON export/import, SQLite snapshot, cost warnings
6. ✅ React UI: login, forced password change, dashboard, 3-step wizard, databases, storage, history/restore, settings
7. ✅ Multi-stage Dockerfile, hardened compose file
8. ✅ Tests: Go unit tests (retention, stream crypto, Argon2id) plus an end-to-end suite against Postgres 16/17, MySQL 8, MariaDB 11, MongoDB 8, Redis 7.4, Valkey 8 and our own in-memory S3 server (`test/s3server`, also unit-tested against the real S3 driver)

## Roadmap (v2 candidates)
- TOTP 2FA, multiple users with read-only role
- Automated **restore verification** (restore into a throwaway container on a schedule; Databasus has this)
- Azure Blob, SFTP, Backblaze B2 native
- `pg_dumpall` / globals (roles) option, MySQL per-database split
- Prometheus `/metrics`, email notifications
- Optional S3 Object Lock (immutable/ransomware-proof backups)
