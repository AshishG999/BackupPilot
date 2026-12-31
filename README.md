# BackupPilot

**Simple, secure, self-hosted database backups in one small container.**
Back up PostgreSQL, MySQL, MariaDB, MongoDB and Redis/Valkey to local disk, Amazon S3 (and R2/MinIO/Wasabi/B2) or Google Cloud Storage, on a schedule, with retention and cloud cost-tiering. You set it up in three steps from a web UI.

1. **Database:** paste a connection URL or enter host and credentials, then click **Test connection**.
2. **Storage:** local folder, S3 or GCS. Pick one or several.
3. **Schedule & retention:** hourly, twice a day, daily, weekly, monthly, yearly or a cron expression, and how many backups to keep.

Docker image: [`ashishg997/backuppilot`](https://hub.docker.com/r/ashishg997/backuppilot) (amd64 + arm64).

Path to a Docker Official Image (`docker pull backuppilot`): [docs/official-image-readiness.md](docs/official-image-readiness.md).

See [docs/competitor-analysis.md](docs/competitor-analysis.md) for how this compares to Databasus, PG Back Web, db-backup and others, and [docs/architecture.md](docs/architecture.md) for the design.

---

## Quick start

```bash
docker compose up -d
docker compose logs backuppilot     # prints the one-time admin password
```

Open http://localhost:8080 and log in as `admin` with the password from the logs. You must choose a new password before you can continue.

Or with plain Docker:

```bash
docker run -d --name backuppilot -p 127.0.0.1:8080:8080 \
  -v backuppilot-data:/data -v backuppilot-backups:/backups \
  --add-host host.docker.internal:host-gateway \
  ashishg997/backuppilot:latest
```

> **Back up `/data`.** It holds `app.db` (settings) and `secret.key` (the master key that encrypts every stored password). Without the key, stored credentials can't be decrypted. You can also export your configuration from **Settings → Export JSON**.

### Reaching your databases
| Database runs… | Use as host |
|---|---|
| In another container on the same compose project / Docker network | the service name, e.g. `postgres` |
| In another compose project | attach the network (`docker network connect myapp_default backuppilot`) and use the service name |
| Directly on the Docker host | `host.docker.internal` (already mapped in the compose file) |
| Managed cloud DB (RDS, Cloud SQL, Atlas…) | its hostname; allow the BackupPilot host's IP in the firewall |

`localhost` means the BackupPilot container itself. The **Test connection** button explains this and other common errors.

## Configuration (environment variables)

| Variable | Default | Purpose |
|---|---|---|
| `TZ` | `UTC` | Timezone used for schedules |
| `ENCRYPTION_KEY` | — | 32-byte master key (base64/hex, `openssl rand -base64 32`). If unset, one is generated into `/data/secret.key` |
| `ADMIN_PASSWORD` | random | Initial admin password (first start only; must be changed at first login) |
| `COOKIE_SECURE` | `false` | Set `true` when served over HTTPS |
| `TRUST_PROXY` | `false` | Use `X-Forwarded-For` for login throttling (only behind your own reverse proxy) |
| `SESSION_TTL` | `12h` | Idle session timeout (absolute maximum: 7 days) |
| `MAX_CONCURRENT_BACKUPS` | `2` | Parallel backup/restore jobs |
| `STALL_TIMEOUT` | `15m` | Abort a run if no data flows for this long (hung upload or dump) |
| `BACKUP_ROOT` | `/backups` | Local destinations must live under this path |
| `DATA_DIR` | `/data` | SQLite DB + master key |
| `LISTEN_ADDR` | `:8080` | HTTP listen address |

## Features

- **Engines:** PostgreSQL 9.2–18 (`pg_dump` 14, 15, 16, 17 and 18 bundled; the version is **auto-matched** to the server), MySQL 5.7–9, MariaDB, MongoDB 4.x–8.x, Redis 6+ and Valkey 7.2+ (built-in client using SCAN/DUMP/RESTORE, so it also works where `SYNC` is blocked; restore into the same or a newer version; Redis Cluster is not supported yet).
- **Streaming pipeline:** `dump → zstd/gzip → optional AES-256-GCM → SHA-256 → every destination at once`. No temp files, so a 200 GB database doesn't need 200 GB of container disk.
- **Destinations:** local folder (atomic `.partial` → rename), S3 and S3-compatible (multipart, any storage class, IAM role support), GCS (resumable upload, storage classes).
- **Cloud cost-tiering:** upload directly to e.g. `STANDARD_IA` / `GLACIER_IR` / `NEARLINE`, **and/or** apply a bucket lifecycle rule such as "after 30 days → IA, after 90 → Glacier IR, delete after 365". The rule is scoped to the backup prefix, and other bucket rules are preserved.
- **Cost & safety warnings:** flags retention that would delete cold-tier objects before their minimum billed duration (early-deletion fees), and archive classes that need rehydration before a restore.
- **Retention:** keep last N, keep within N days, and GFS (daily/weekly/monthly/yearly). It runs per destination, only after a successful backup, and **the newest good backup is never deleted**.
- **Restore** from the UI into the same or another database (typed confirmation required), with checksum verification. **Download** any backup.
- **Self-describing backups:** every file gets a `*.manifest.json` sidecar (engine, versions, SHA-256, restore command). Encrypted files can be decrypted offline with `backuppilot decrypt`.
- **Reliability:** per-plan timeout, stall watchdog, no overlapping runs, **partial** status when only some destinations succeed, interrupted runs marked failed after a restart, webhook/Slack/Discord alerts.
- **Portability:** export the whole configuration as JSON. It's encrypted with your passphrase when secrets are included, and can be imported into a fresh instance (merge or replace). There's also a 1-click SQLite snapshot download.

## Security model

- **Auth:** single admin, Argon2id (64 MiB, t=3) password hashes. First-boot password is random (or `ADMIN_PASSWORD`) with a **forced change**. Login throttling with exponential lockout per IP. `docker exec backuppilot backuppilot reset-password` recovers access.
- **Sessions:** 256-bit random tokens. Only their SHA-256 is stored. Cookies are `HttpOnly` + `SameSite=Strict` (+ `Secure` with `COOKIE_SECURE`). A password change logs out other sessions.
- **CSRF:** state-changing requests need a custom header (forcing a CORS preflight that is never granted) and a matching `Origin`.
- **Headers:** strict CSP (`script-src 'self'`), `frame-ancestors 'none'`, `nosniff`, `no-store` on the API.
- **Secrets at rest:** DB passwords, URLs, S3 keys, GCS JSON keys, encryption passphrases and webhook URLs are encrypted with AES-256-GCM under the master key, bound with purpose-specific AAD. The API never returns them, only masked hints. A changed master key is detected at boot.
- **Credentials never on the command line:** `PGPASSWORD` env, a 0600 MySQL option file, and a 0600 mongodump config file in a 0700 temp dir that is deleted right after.
- **Container:** `tini` as PID 1. Starts as root only to fix `/data` and `/backups` ownership, then drops to uid 10001 (or start directly with `--user 10001:10001`). The compose file uses a read-only root filesystem, `cap_drop: ALL` and `no-new-privileges`, and binds to `127.0.0.1` by default. Local destinations are confined to `/backups`.
- **Backups:** optional AES-256-GCM chunked stream encryption (Argon2id-derived key, chunk counter + final-chunk flag, so truncation, reordering and tampering are detected).

### Minimal cloud permissions
**AWS S3** (scope to your bucket):
```json
{ "Version": "2012-10-17", "Statement": [
  { "Effect": "Allow", "Action": ["s3:PutObject","s3:GetObject","s3:DeleteObject","s3:AbortMultipartUpload"], "Resource": "arn:aws:s3:::my-bucket/backuppilot/*" },
  { "Effect": "Allow", "Action": ["s3:GetLifecycleConfiguration","s3:PutLifecycleConfiguration"], "Resource": "arn:aws:s3:::my-bucket" }
]}
```
The second statement is only needed for automatic tiering.

**GCS:** `Storage Object Admin` on the bucket. Add `Storage Admin` (or `storage.buckets.get` + `storage.buckets.update`) only for lifecycle rules.

## Restoring without BackupPilot

```bash
# encrypted? decrypt first (inside the container or with the binary)
BP_PASSPHRASE='your passphrase' backuppilot decrypt -in shop_20261230-020000Z.dump.zst.enc -out shop.dump.zst
zstd -d shop.dump.zst
pg_restore --clean --if-exists --no-owner -d shop shop.dump      # PostgreSQL (custom format)
mysql shop < shop.sql                                            # MySQL/MariaDB
mongorestore --archive=shop.archive --drop                       # MongoDB
BP_REDIS_URL='redis://:password@cache:6379' backuppilot redis-restore -in cache.redis.zst   # Redis/Valkey (also reads .zst/.gz/.enc directly)
```

## Development

```bash
# backend (Go 1.26) — no local Go needed:
docker run --rm -v "$PWD":/src -w /src golang:1.27-trixie go test ./...
# frontend
cd web && npm ci && npm run dev        # proxies /api to :8080
# full image
docker build -t ashishg997/backuppilot:latest .
# end-to-end test against real Postgres 16/17, MySQL 8, MariaDB 11, Mongo 8 and our in-memory S3 server (test/s3server)
docker compose -f test/docker-compose.e2e.yml up -d && python3 test/e2e.py
```

Project layout:
```
cmd/backuppilot/      main: serve, reset-password, decrypt, healthcheck
internal/api/         HTTP API (chi) + embedded SPA
internal/auth/        sessions, CSRF guard, login rate limiting
internal/backup/      streaming backup/restore runner, retention
internal/engine/      pg_dump / mariadb-dump / mongodump wrappers + version matching + hints
internal/storage/     local, S3, GCS drivers + lifecycle management
internal/store/       SQLite schema, migrations, queries
internal/secure/      master key, AES-256-GCM, Argon2id, stream encryption
internal/scheduler/   cron presets & scheduling
internal/configio/    JSON export / import
internal/notify/      webhook / Slack / Discord
web/                  React + TypeScript + Vite + Tailwind UI (embedded via go:embed)
```

## License

[MIT](LICENSE). The image also contains PostgreSQL client tools (PostgreSQL License), the MariaDB client (GPL-2.0) and MongoDB Database Tools (Apache-2.0), each under its own license.
