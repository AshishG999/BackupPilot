# BackupPilot — Competitor Analysis & Break-Point Report

_Checked 2026-12-30 against GitHub repos, READMEs, docs and issue trackers. Star counts and releases are from the GitHub API on that date. Items marked **unverified** could not be confirmed._

This report merges the in-house drafts (`imp.txt`, `Compatitor-analysisi.md`, `need to do.md`) with fresh research. **Several draft claims were wrong or out of date.** Section 1 lists the corrections, because they change where we can actually win.

---

## 1. Corrections to our earlier drafts

| Draft claim | Reality (Dec 2026) | Impact on us |
|---|---|---|
| Databasus has a "heavy footprint, complex enterprise features" | It is heavy: an embedded PostgreSQL 17 with ~178 MiB idle RAM (#1005). But it is also **far more mature than we assumed**: GFS retention, an S3 storage-class picker (since Apr 2026), AES-256-GCM backups, restore verification, multi-user/RBAC/2FA. | Databasus is the real competitor, so we can't win on raw feature count. We win on **simplicity, footprint, GCS, age-based tiering and safe retention**. |
| Databasus supports GCS and Google Drive | **No native GCS.** Google Drive was **removed** in Nov 2026 as a breaking change. | GCS (with storage classes and lifecycle) is a real gap we can fill. |
| nfrastack/db-backup is env-var only | v5 is a Go binary that also reads YAML configs. | Still CLI-only with no UI. **GCS, Azure, GFS retention and GPG encryption are paid only.** |
| PG Back Web: Postgres-only, external PG required | Confirmed. | It is being renamed "UFO Backup" and may add more engines later. |
| nomad4tech/backup-manager: Java/Spring | Confirmed (Java 21, H2). Only 10 stars, no restore, no encryption, default **admin/admin**. | Not a serious competitor, but a useful list of anti-patterns. |

---

## 2. Market landscape

| | **Databasus** | **PG Back Web** | **nfrastack db-backup** | **nomad4tech** | **Backrest** | **gobackup** | **postgres-backup-local** | **BackupPilot (us)** |
|---|---|---|---|---|---|---|---|---|
| License | Apache-2.0 | AGPL-3.0 | AGPL + paid editions | MIT | GPL-3.0 | MIT | MIT | MIT (proposed) |
| Stack | Go + React | Go | Go (v5) | Java/Spring + React | Go + restic | Go | Shell | **Go + React (embedded), one binary** |
| Stars / last release | ~9.5k / Dec 2026 | ~2.7k / Dec 2026 | ~1.6k / Dec 2026 | 10 / Apr 2026 | ~8.3k / Dec 2026 | ~3.1k / Dec 2026 | ~1.2k | — |
| UI | Web | Web | None | Web | Web | Minimal | None | **Web, 3-step wizard** |
| Databases | PG 12–19, MySQL, MariaDB, Mongo, SQLite | PG only | 9 engines | PG, MySQL, MariaDB | none natively | 10 engines | PG only | PG 13–18, MySQL, MariaDB, MongoDB |
| Own state store | **Embedded PG 17** | **External PG required** | Stateless + journal | H2 | Local dir | YAML | none | **SQLite (WAL), one file** |
| Destinations | Local, S3, R2, Azure, NAS, FTP, SFTP | Local, S3 | FS, S3, WebDAV (GCS/Azure **paid**) | Local, S3 | All restic backends | Many | Local | Local, S3 (+MinIO/R2/Wasabi/B2), **GCS** |
| Several destinations per backup | Yes | No | Yes | No | — | Yes | No | **Yes, streamed in parallel** |
| Retention | Time, count, GFS, size | Days only (#121) | Keep-N (GFS **paid**) | Keep-N | restic forget | Keep-N | Folder rotation | Keep-N + days + **GFS**, with a **never-delete-last-good** guard |
| Storage class at upload | S3 only | No | unverified | No | unverified | S3 | No | **S3 and GCS** |
| **Lifecycle tiering by age** | **No** (one class per storage) | No | No | No | No | No | No | **Yes: S3 & GCS lifecycle rules managed from the UI** |
| Backup encryption | AES-256-GCM | unverified | age (GPG paid) | No | restic | OpenSSL | No | AES-256-GCM, passphrase-based, **decryptable without the app** |
| Stored credentials encrypted | Yes | Yes | n/a | **SSH password in plaintext** | unverified | No | n/a | AES-256-GCM under a master key |
| Auth | Multi-user, RBAC, 2FA | Single user | none | **admin/admin default** | user/pass | basic | none | Single admin, Argon2id, **random first-boot password + forced change** |
| Restore from UI | Yes + verification | Yes (gets stuck, #96) | CLI | **No** | files | No | manual | Yes, with typed confirmation |
| Config export/import | unverified | No | files | No | — | YAML | — | **Yes: JSON (passphrase-encrypted when secrets are included) + raw SQLite** |
| Failure notifications | Yes | Webhook only (#56) | Yes (was #39) | No | Yes | Yes | No | Webhook / Slack / Discord |
| Idle footprint | ~178 MiB RAM (#1005) | App + separate PG | small | JVM | small | small | small | **Target < 40 MiB RAM, one container** |

Other options worth knowing:
- **SaaS:** SimpleBackups costs $49–299/mo, can't be self-hosted, and puts GFS behind a paid tier. SnapShooter is now part of DigitalOcean (current status unverified).
- **Heavyweight PG tools:** pgBackRest and Barman do physical backups with PITR. They are excellent for large clusters, but CLI-only, Postgres-only and need ops expertise. They solve a different problem.

---

## 3. Break points found in competitors, and how BackupPilot handles each

Each row is a real failure reported by users, with its source, and the concrete mechanism we use against it.

| # | Break point | Evidence | BackupPilot countermeasure |
|---|---|---|---|
| 1 | **Retention deletes the only good backup**, or deletes it before the new one succeeds | Databasus #1007, #1004 | Retention runs **only after a fully successful upload**, works **per destination**, and **always keeps the newest successful backup** whatever the policy. Only files recorded in our DB are ever deleted; we never list a bucket and delete. |
| 2 | **Retention silently stops working**: the loop aborts on the first error, and a missing file blocks it forever | PG Back Web #50 (open since 2024) | Each deletion is independent and errors are logged per item. "File already gone" counts as deleted. |
| 3 | **Uploads hang forever** and hold a long transaction open on the source DB (blocks autovacuum) | PG Back Web #165 | Every run has a **hard timeout** plus a **stall watchdog**: no bytes for N minutes aborts the run and kills the dump process. |
| 4 | **pg_dump version mismatch** | PG Back Web #185, db-backup #261, postgres-backup-local #63, Databasus #417 | The image bundles **pg_dump 13–18**. We detect the server's major version on every run and use the matching binary. If the server is newer than every bundled client, the run fails with a clear message. |
| 5 | **Temp disk fills up** because the dump is written to `/tmp` before upload | db-backup #305, gobackup #197 | **Zero temp disk.** The pipeline is `dump stdout → compress → (encrypt) → SHA-256 → fan-out → S3/GCS multipart`, all streamed in memory. Local destinations write `*.partial` and rename atomically. |
| 6 | **Silent failures**: "finished, but no backup" | db-backup #293, #350, #572; postgres-backup-local #20, #167; restic forum | We check the dump exit code and stderr, reject empty output, store **size + SHA-256** per run, mark a run **partial** when only some destinations succeed, and send **webhook/Slack/Discord alerts** on failure. |
| 7 | **localhost-in-Docker** confusion | Databasus #51, #90; PG Back Web #109; postgres-backup-local #42 | **Test Connection** turns errors into plain hints: "localhost is this container", use `host.docker.internal` or the compose service name, check the port and the firewall. |
| 8 | **Backups unusable without the tool** (tied to its metadata/key) | Databasus #102 | Standard formats (`pg_dump -Fc`, SQL, mongo archive) plus standard `zstd`/`gzip`. Each backup gets a `*.manifest.json` sidecar. Encrypted files open with `backuppilot decrypt` and the passphrase alone; the app DB is not needed. |
| 9 | **A second database just to store settings** | PG Back Web (external PG), Databasus (embedded PG 17, high RAM) | **SQLite in WAL mode** (pure Go, no CGO): one file in `/data`, exportable from the UI. |
| 10 | **Insecure defaults** | nomad4tech (admin/admin, CORS `*`, plaintext SSH password) | A **random admin password printed once** to the logs, a **forced change on first login**, Argon2id, HttpOnly + SameSite=Strict cookies, a CSRF header plus Origin check, login rate limiting, a strict CSP, and AES-256-GCM for every stored secret. |
| 11 | **Paywalled essentials** | db-backup (GCS, Azure, GFS, GPG are paid) | GCS, GFS, encryption and lifecycle are all included. |
| 12 | **Breaking upgrades / lost settings** | Databasus #168, GDrive removal; db-backup #274 | Versioned SQL migrations, a raw SQLite snapshot download, and a **portable JSON export** keyed by names, not IDs. |
| 13 | **Lost master key = undecryptable secrets** | general | The key fingerprint is stored at boot. If the key changes, the app **refuses to start** and explains why instead of failing later. |
| 14 | **Bind-mount permission errors** | Databasus #224, postgres-backup-local #168 | Separate `/data` (state) and `/backups` (local files). `Test` checks that a destination is writable and reports free space. |
| 15 | **Lost admin password** | general | `docker exec backuppilot backuppilot reset-password` |

---

## 4. Where we win: positioning

**"The simplest safe way to back up your databases: one small container, three steps, cheap cloud storage."**

1. **3-step setup:** Database (URL or fields + Test) → Where to store (Local / S3 / GCS) → When and how long (Twice daily … Yearly / cron + keep-N/GFS).
2. **Cost-aware cloud storage:** pick the upload storage class, then apply a lifecycle rule (e.g. *Standard → Standard-IA after 30 days → Glacier IR after 90 → delete after 365*) on S3 **and** GCS from the UI. We warn about minimum-storage-duration fees when retention would delete a cold-tier object early.
3. **Light:** one Go binary, SQLite, no second database, and a small RAM footprint.
4. **Portable:** export the whole configuration and restore it into a fresh container in seconds.
5. **Honest failure handling:** watchdogs, partial-success status, SHA-256, and alerts.

### Intentionally out of scope for v1
- Multi-user/RBAC/2FA (Databasus has them; our audience is solo devs and small teams). Planned for v2: TOTP.
- PITR/WAL archiving (use pgBackRest for that).
- Docker-socket auto-discovery. Mounting the socket gives root-equivalent access, so we use networking hints instead.
- Azure, SFTP, FTP. Easy to add later behind the `storage.Driver` interface.

---

## 5. Sources
- Databasus: https://github.com/databasus/databasus (README, Dockerfile, migrations), https://databasus.com/storages, issues #51 #90 #102 #168 #224 #417 #1004 #1005 #1006 #1007 #1030
- PG Back Web: https://github.com/eduardolat/pgbackweb, issues #50 #56 #58 #96 #109 #111 #121 #125 #165 #185
- nfrastack db-backup: https://github.com/nfrastack/db-backup, https://nfrastack.com/db-backup/editions, issues #39 #261 #274 #293 #305 #350 #572
- nomad4tech backup-manager: https://github.com/nomad4tech/backup-manager
- Backrest: https://github.com/garethgeorge/backrest, issues #490 #775 #1145; https://forum.restic.net/t/failed-database-dump-results-in-valid-snapshot/6014
- gobackup: https://github.com/gobackup/gobackup, issues #154 #193 #197 #292
- postgres-backup-local: https://github.com/prodrigestivill/docker-postgres-backup-local, issues #20 #42 #54 #60 #63 #167 #168
- SimpleBackups pricing: https://simplebackups.com/pricing · SnapShooter: https://docs.digitalocean.com/notes/2023/snapshooter-acquisition
- pgBackRest: https://github.com/pgbackrest/pgbackrest · Barman: https://github.com/EnterpriseDB/barman
