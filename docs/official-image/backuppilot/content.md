What is BackupPilot?
====================

BackupPilot is a self-hosted web application that schedules and manages backups of PostgreSQL, MySQL, MariaDB, MongoDB and Redis/Valkey databases. Backups are streamed (without temporary files) through zstd or gzip compression and optional AES-256-GCM encryption to a local volume, Amazon S3 or S3-compatible storage, or Google Cloud Storage. Retention policies (keep last N, keep N days, daily/weekly/monthly/yearly) and cloud storage-class tiering are managed from the same interface.

> [github.com/AshishG999/BackupPilot](https://github.com/AshishG999/BackupPilot)

%%LOGO%%

How to use this image
=====================

Start a BackupPilot instance
----------------------------

```console
$ docker run -d --name some-backuppilot -p 127.0.0.1:8080:8080 -v backuppilot-data:/data -v backuppilot-backups:/backups %%IMAGE%%
```

On first start an `admin` account is created and its one-time password is printed to the container log:

```console
$ docker logs some-backuppilot 2>&1 | grep 'password:'
```

Open `http://localhost:8080`, sign in, and choose a new password (required at first login). A backup plan is then created in three steps: the database (connection URL or host and credentials, with a connection test), one or more storage destinations, and a schedule with a retention policy.

Connecting to databases
-----------------------

Inside the container, `localhost` refers to the container itself. Use the service or container name of a database on the same Docker network, `host.docker.internal` (with `--add-host host.docker.internal:host-gateway`) for a database running on the Docker host, or the hostname of a managed database service.

... via [`docker compose`](https://github.com/docker/compose)
--------------------------------------------------------------

Example `compose.yaml` for `%%IMAGE%%` together with a PostgreSQL database to back up:

```yaml
services:
  backuppilot:
    image: %%IMAGE%%
    restart: always
    ports:
      - 127.0.0.1:8080:8080
    volumes:
      - backuppilot-data:/data
      - backuppilot-backups:/backups

  db:
    image: postgres
    restart: always
    environment:
      POSTGRES_PASSWORD: example

volumes:
  backuppilot-data:
  backuppilot-backups:
```

Run `docker compose up`, then add a database in the web interface with host `db`, port `5432`, user `postgres`.

Environment Variables
---------------------

All variables are optional.

### `TZ`

Timezone used to evaluate backup schedules (default `UTC`), for example `Europe/Berlin`.

### `ENCRYPTION_KEY`

A 32-byte key, base64 or hex encoded (for example the output of `openssl rand -base64 32`), used to encrypt stored database passwords and cloud credentials with AES-256-GCM. If unset, a key is generated on first start and stored in `/data/secret.key`. The same key is required to read an existing `/data/app.db`.

### `ADMIN_PASSWORD`

Initial password for the `admin` account, used only when no account exists yet. It must be changed at first login. If unset, a random password is generated and printed to the log.

### `COOKIE_SECURE`

Set to `true` when BackupPilot is served over HTTPS (for example behind a reverse proxy) so session cookies are marked `Secure`.

### `TRUST_PROXY`

Set to `true` to use the `X-Forwarded-For` header for login rate limiting. Only enable this behind a reverse proxy you control.

### `MAX_CONCURRENT_BACKUPS`, `STALL_TIMEOUT`, `SESSION_TTL`

Number of parallel backup or restore jobs (default `2`), how long a run may go without transferring data before it is aborted (default `15m`), and the idle session timeout (default `12h`).

Where to Store Data
-------------------

-	`/data` contains the SQLite configuration database (`app.db`) and the generated master key (`secret.key`). Back it up: without the key, stored credentials cannot be decrypted. The configuration can also be exported from the web interface as a JSON file.
-	`/backups` is the root directory for local backup destinations. Local destinations cannot be created outside this path.

When the container starts as `root` (the default), the entrypoint changes the ownership of `/data` and `/backups` to the `backuppilot` user (UID `10001`) and then drops privileges. To run without any root process, start the container with `--user 10001:10001` and make sure both directories are writable by that UID, for example:

```console
$ mkdir -p ./data ./backups && sudo chown 10001:10001 ./data ./backups
$ docker run -d --user 10001:10001 -v "$PWD/data":/data -v "$PWD/backups":/backups -p 127.0.0.1:8080:8080 %%IMAGE%%
```

Bundled client tools
--------------------

The image contains `pg_dump`/`pg_restore` for PostgreSQL 14 to 18 (17 and 18 from Alpine packages, 14 to 16 built from the official PostgreSQL source), the MariaDB client (used for both MySQL and MariaDB) from Alpine, and MongoDB Database Tools. Redis and Valkey are backed up by a client built into BackupPilot, so they need no extra tools. For PostgreSQL, the client matching the server's major version is selected automatically, which avoids version mismatch errors.

Restoring backups without BackupPilot
-------------------------------------

Backup files use the standard formats of the database tools (`pg_dump` custom format, SQL, `mongodump` archive), compressed with zstd or gzip. A `.manifest.json` file next to each backup records its checksum and the commands needed to restore it. Encrypted backups can be decrypted with the passphrase alone:

```console
$ docker run --rm -i -e BP_PASSPHRASE %%IMAGE%% backuppilot decrypt < backup.dump.zst.enc > backup.dump.zst
```

Resetting the admin password
----------------------------

```console
$ docker exec some-backuppilot backuppilot reset-password
```
