# Security Policy

## Supported versions

| Version | Supported |
|---|---|
| 1.x (latest minor) | ✅ security fixes |
| older | ❌ please upgrade |

The Docker image is rebuilt for every release. A weekly automated rebuild (`.github/workflows/rebuild.yml`) republishes the latest release whenever Alpine ships security updates for the base image (`alpine:3.25`) or the bundled PostgreSQL and MariaDB client packages, so fixes arrive without a new version number.

## Reporting a vulnerability

**Please do not open a public GitHub issue for security problems.**

Report privately through [GitHub Security Advisories](https://github.com/AshishG999/BackupPilot/security/advisories/new), or by email to **ashishgholap987@gmail.com** with the subject `BackupPilot security`.

Please include:
- the affected version (`docker run --rm ashishg997/backuppilot version`)
- steps to reproduce, and the impact you observed

You will receive an acknowledgement within **3 business days** and a status update at least every 7 days until the issue is resolved. Fixed issues are disclosed in the release notes once a patched image is published.

## Security design (summary)

- Stored credentials are encrypted with AES-256-GCM under a master key (`ENCRYPTION_KEY` or `/data/secret.key`).
- Admin passwords use Argon2id; the first-start password must be changed at first login.
- Session cookies are `HttpOnly` and `SameSite=Strict`; state-changing API requests require a CSRF header and matching `Origin`.
- The service runs as an unprivileged user (UID 10001) under `tini`.
- Every download in the `Dockerfile` is verified (PostgreSQL 14–16 source tarballs by SHA-256, MongoDB tools by pinned git commit, Alpine packages by apk signatures).
- PostgreSQL 14–16 clients are built from source, so security scanners don't see them as packages; they track the latest upstream minor release and are bumped in the `Dockerfile` when PostgreSQL publishes one.

See the [README](README.md#security-model) for details.
