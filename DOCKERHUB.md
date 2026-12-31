# BackupPilot

**Simple, secure, self-hosted database backups in one small container.**

Back up **PostgreSQL, MySQL, MariaDB, MongoDB and Redis / Valkey** to **local disk, Amazon S3 (and R2 / MinIO / Wasabi / B2) or Google Cloud Storage**, on a schedule, with retention and automatic cloud storage tiering. You set it up in three steps from a clean web UI. No YAML, no 30 environment variables, no second database.

- 🐙 **Source & docs:** https://github.com/AshishG999/BackupPilot
- 🏷️ **Tags:** `latest`, `1`, `1.0`, `1.0.2` · **Platforms:** `linux/amd64`, `linux/arm64` · **Base:** Alpine 3.25 · **Known CVEs:** 0 (Docker Scout)

---

## Quick start

```bash
docker run -d --name backuppilot \
  -p 127.0.0.1:8080:8080 \
  -v backuppilot-data:/data \
  -v backuppilot-backups:/backups \
  --add-host host.docker.internal:host-gateway \
  --restart unless-stopped \
  ashishg997/backuppilot:latest

docker logs backuppilot     # shows the one-time admin password
```

Open **http://localhost:8080** and sign in as `admin` with the password from the logs. You'll be asked to choose your own password at first login.

Then create a backup plan in 3 steps:

1. **Database:** paste a connection URL (`postgres://…`, `mysql://…`, `mongodb://…`, `redis://…`) or enter host and credentials, then click **Test connection**.
2. **Storage:** a local folder, an S3 bucket or a GCS bucket. You can pick several; backups stream to all of them at once.
3. **Schedule & retention:** Hourly · Twice a day · Daily · Weekly · Monthly · Yearly · Custom cron, plus how many backups to keep.

## Docker Compose

```yaml
services:
  backuppilot:
    image: ashishg997/backuppilot:latest
    container_name: backuppilot
    restart: unless-stopped
    ports:
      - "127.0.0.1:8080:8080"
    environment:
      TZ: UTC                      # schedules run in this timezone, e.g. Asia/Kolkata
    volumes:
      - backuppilot-data:/data     # settings DB + master key, back this up!
      - backuppilot-backups:/backups
    extra_hosts:
      - "host.docker.internal:host-gateway"
    read_only: true
    tmpfs: ["/tmp:size=64m,mode=1777"]
    security_opt: ["no-new-privileges:true"]
    cap_drop: [ALL]

volumes:
  backuppilot-data:
  backuppilot-backups:
```

---

## Features

| | |
|---|---|
| **Databases** | PostgreSQL 9.2–18 (bundled `pg_dump` 14–18, **auto-matched to your server version**), MySQL 5.7–9, MariaDB, MongoDB 4.x–8.x, Redis 6+ and Valkey (built-in client, no extra tools) |
| **Storage** | Local folder · Amazon S3 & S3-compatible (R2, MinIO, Wasabi, B2…) · Google Cloud Storage |
| **Schedules** | Hourly, twice daily, daily, weekly, monthly, yearly, or any cron expression |
| **Retention** | Keep last N · keep N days · smart GFS (daily / weekly / monthly / yearly). The newest good backup is **never** deleted |
| **Cloud cost savings** | Upload straight to `STANDARD_IA`, `GLACIER_IR`, `NEARLINE`, `COLDLINE`… and/or auto-tier older backups with S3 & GCS lifecycle rules. Warns you about early-deletion fees |
| **Zero temp disk** | `dump → zstd/gzip → AES-256-GCM → upload` is fully streamed. A 200 GB database doesn't need 200 GB of container disk |
| **Encryption** | Optional AES-256-GCM backup encryption; decrypt anywhere with `backuppilot decrypt` and your passphrase |
| **Restore** | One-click restore into the same or another database (typed confirmation), with SHA-256 verification. Download any backup |
| **Reliability** | Timeouts, stall watchdog, "partial" status if one storage fails, checksums, self-describing `.manifest.json` per backup |
| **Alerts** | Webhook, Slack or Discord on failure (and optionally on success) |
| **Portability** | Export the entire setup as JSON (passphrase-encrypted when it includes secrets) and import it into a new instance in seconds |
| **Lightweight** | One Go binary + SQLite. About **8 MB RAM** idle |

---

## Configuration

| Variable | Default | Description |
|---|---|---|
| `TZ` | `UTC` | Timezone for schedules |
| `ENCRYPTION_KEY` | auto | 32-byte master key (`openssl rand -base64 32`). If unset, one is generated into `/data/secret.key` |
| `ADMIN_PASSWORD` | random | Initial admin password, used on first start only; must be changed at first login |
| `COOKIE_SECURE` | `false` | Set `true` when served over HTTPS |
| `TRUST_PROXY` | `false` | Trust `X-Forwarded-For` (only behind your own reverse proxy) |
| `SESSION_TTL` | `12h` | Idle session timeout |
| `MAX_CONCURRENT_BACKUPS` | `2` | Parallel backup/restore jobs |
| `STALL_TIMEOUT` | `15m` | Abort a run when no data flows for this long |

### Volumes

| Path | Purpose |
|---|---|
| `/data` | SQLite settings database (`app.db`) and master key (`secret.key`). **Back this up.** Without the key, stored passwords can't be decrypted |
| `/backups` | Root for local-disk backup destinations. To use a host folder: `mkdir backups && sudo chown 10001:10001 backups`, then `-v ./backups:/backups` |

### Port
`8080`: web UI and API. Bind it to `127.0.0.1` and put a TLS reverse proxy (Caddy, Traefik, Nginx) in front for remote access.

---

## Connecting to your databases

`localhost` inside the container means the container itself. Use instead:

| Your database runs… | Host to enter |
|---|---|
| In a container on the same Docker network | its service / container name, e.g. `postgres` |
| In another compose project | `docker network connect <project>_default backuppilot`, then the service name |
| Directly on the Docker host | `host.docker.internal` |
| Managed cloud DB (RDS, Cloud SQL, Atlas…) | its hostname (allow the BackupPilot host's IP in the firewall) |

The **Test connection** button detects these mistakes and explains how to fix them.

---

## Security

- Non-root user (uid 10001); works with a read-only root filesystem and `cap_drop: ALL`
- Random first-boot admin password, **forced change** on first login, Argon2id hashing, login rate limiting
- `HttpOnly` + `SameSite=Strict` session cookies, CSRF protection, strict Content-Security-Policy
- Every stored database password, cloud key and webhook URL is **encrypted at rest** with AES-256-GCM
- Credentials are never passed on the command line of the dump tools
- Local destinations are confined to `/backups`

Forgot the admin password?
```bash
docker exec backuppilot backuppilot reset-password
```

## Restoring without BackupPilot

Backups are standard formats, so you're never locked in:

```bash
BP_PASSPHRASE='…' backuppilot decrypt -in db.dump.zst.enc -out db.dump.zst   # only if encrypted
zstd -d db.dump.zst
pg_restore --clean --if-exists --no-owner -d mydb db.dump    # PostgreSQL
mysql mydb < db.sql                                         # MySQL / MariaDB
mongorestore --archive=db.archive --drop                    # MongoDB
BP_REDIS_URL='redis://:pw@host:6379' backuppilot redis-restore -in db.redis.zst   # Redis / Valkey (also reads .zst/.gz/.enc directly)
```

---

**Issues, feature requests and source:** https://github.com/AshishG999/BackupPilot
