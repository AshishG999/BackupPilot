# Docker Official Image readiness: `docker pull backuppilot`

_Last reviewed: 2026-12-30. Requirements come from the [official-images README](https://github.com/docker-library/official-images/blob/master/README.md), the [NEW-IMAGE-CHECKLIST](https://github.com/docker-library/official-images/blob/master/NEW-IMAGE-CHECKLIST.md) and the [docs repo README](https://github.com/docker-library/docs/blob/master/README.md)._

The program is **free**. It costs maintenance commitment, not money. Docker builds, signs and hosts the image; we keep it updated.

## Summary

| Area | Status |
|---|---|
| Dockerfile meets review guidelines | ✅ done |
| Multi-arch (amd64, arm64v8) | ✅ done |
| Docs-repo content ready | ✅ done (`docs/official-image/backuppilot/`) |
| Library definition file generator | ✅ done (`generate-stackbrew-library.sh`) |
| CI + tag-based releases | ✅ done (`.github/workflows/`) |
| **OSI-approved LICENSE file** | ❌ **blocker**: needs owner decision |
| **Git repository object format** | ⚠️ **likely blocker**: repo uses SHA-256 commits |
| Maturity / adoption | ⏳ needs time: releases, users, issue activity |

## 1. NEW-IMAGE-CHECKLIST, item by item

| Checklist item | Status | Notes |
|---|---|---|
| Associated with or contacted upstream? | ✅ | We *are* upstream (project author maintains the image). |
| Available under an OSI-approved license? | ❌ | No `LICENSE` file yet. MIT or Apache-2.0 recommended. Bundled tools are OSI-licensed: PostgreSQL License, GPL-2.0 (MariaDB client), Apache-2.0 (MongoDB Database Tools). |
| Fits a common category ("service", "language stack", "base distribution")? | ✅ | "Service", like `ghost`, `nextcloud`, `matomo`. Docs categories: `databases-and-storage`, `security`. |
| Reasonably popular, or solves a particular use case well? | ⏳ | Strong use-case argument (see §5); popularity must be built first. |
| Docs PR exists? | ✅ ready | Files prepared in `docs/official-image/backuppilot/`; open together with the library PR. |
| Dockerization review (best practices, cache gotchas) | ✅ ready | See §2. |
| 2+ official-images maintainer reviews | ⏳ | Happens after submission. |
| Existing official images considered as a base? | ✅ | Built `FROM node`, `FROM golang`, runtime `FROM debian:bookworm-slim` (all official). |
| `FROM scratch` tarball rules | n/a | |
| Passes current tests + simple new tests | ✅ expected | Image is a long-running service; `docker run backuppilot bash`, `--help`, `version` work. CI runs 47 end-to-end checks against real databases. |

## 2. Dockerfile review guidelines

| Guideline | How BackupPilot meets it |
|---|---|
| **Only official images** (no `# syntax=` frontend, no third-party bases) | `node:22-bookworm-slim`, `golang:1.26-bookworm`, `debian:bookworm-slim`. The `# syntax=` line and BuildKit cache mounts were removed. |
| **Verify every download** | PGDG apt key is checked against its **full fingerprint** `B97B0AFCAA1A47F044F244A07FCC7D46ACCC4CF8` and used via `signed-by=`. Debian packages are verified by apt. MongoDB Tools `.deb` is checked against an **embedded SHA-256 per architecture** (`sha256sum --strict --check`). |
| Signatures where published | MongoDB publishes `.sig` files, but its signing key `D4E45C292A5C94962F0D10E13132835C1D925D5B` is **not** on keys.openpgp.org, keyserver.ubuntu.com or pgp.mongodb.com, so the signature can't be checked. The guidelines accept https + embedded checksum in that case (documented in the Dockerfile). |
| **Repeatability**: pin the main software | App version via `BACKUPPILOT_VERSION`; `go.sum` and `package-lock.json` lock dependencies (`go mod verify`, `npm ci`); `MONGO_TOOLS_VERSION` and PostgreSQL majors pinned. |
| **init / PID 1** | `tini` (Debian package) is PID 1; it reaps the `pg_dump`/`mysqldump`/`mongodump` children and forwards signals. Clean stop measured at 0.2 s. |
| **Consistency**: `docker run image bash` | `ENTRYPOINT ["tini","--","docker-entrypoint.sh"]`, `CMD ["backuppilot"]`; the entrypoint runs any other command via `exec "$@"`. Subcommands work directly: `docker run backuppilot version`. |
| **Privileges** | Starts as root only to `chown` `/data` and `/backups`, then `setpriv` drops to UID 10001 (gosu-style, using util-linux, which is already in the base). `--user 10001:10001` is supported; never needs `--privileged`. |
| **Clarity**: logic in `RUN`, small entrypoint | The entrypoint is 25 lines (subcommand shortcut + ownership fix + privilege drop). |
| **Arch detection via `dpkg --print-architecture`** | Used for the MongoDB package selection. |
| **Cacheability**: specific `COPY` paths, stable layers first | User/group, then system packages, then DB clients, then the app binary. |
| Multi-arch | `Architectures: amd64, arm64v8` (subset of `debian:bookworm-slim`). Go cross-compiles natively when built with BuildKit and falls back to a native build without it. |

## 3. Blockers that need your decision

### 3.1 License (required)
Docker only accepts OSI-licensed software. The docs and image labels already say **MIT**, but the repository has no `LICENSE` file, so legally the code is "all rights reserved".
→ **Action:** confirm MIT (or choose Apache-2.0) and add `LICENSE`.

### 3.2 SHA-256 Git repository (very likely a blocker)
`github.com/AshishG999/BackupPilot` was created with Git's newer **SHA-256 object format**, so commit IDs are 64 hex characters. The official-images `GitCommit:` field and the `bashbrew` build tool are documented and used everywhere with 40-hex SHA-1 commits; nothing indicates SHA-256 repositories are supported. Much other tooling is also unproven with SHA-256 repos: GitHub Actions checkout, Dependabot, many CI and security scanners.
→ **Recommended action:** recreate the GitHub repository in the standard SHA-1 format, then re-push. This is irreversible for existing commit IDs and links, so it must be done deliberately and before the first official release. Only two commits exist today, so this is the cheapest time to do it.

### 3.3 Maintainer identity
The library file needs `Name <email> (@github)`. It currently says `Ashish G <ashishgholap987@gmail.com> (@AshishG999)`.
→ **Action:** confirm the full name to publish (edit `generate-stackbrew-library.sh`).

## 4. What reviewers will also look for (process, not code)

1. **Maintenance track record:** several tagged releases, timely updates when PostgreSQL, MongoDB tools or Debian publish security fixes, and issues answered. Docker states: _"We expect and require a commitment to maintain your image (including and especially timely updates)."_
2. **Adoption signals:** GitHub stars, Docker Hub pulls of `ashishg997/backuppilot`, issues and discussions from real users. There's no published threshold, but brand-new single-author projects are commonly asked to wait.
3. **Security releases:** email `doi@docker.com` a few business days before a security fix, and title the PR `[security] …`.

## 5. Use-case argument for the PR description

> BackupPilot is a self-hosted backup manager for PostgreSQL, MySQL, MariaDB and MongoDB with a web UI. It fills a gap between single-engine tools (pgbackweb, postgres-backup-local) and env-var-only containers (db-backup): one small container (~8 MB RAM idle, SQLite state, no extra database), a 3-step setup, `pg_dump` 14–18 matched automatically to the server version, zero-temp-disk streaming to local/S3/GCS, retention that never removes the last good backup, and S3/GCS storage-class tiering. It's pure Go on top of official `debian`, `golang` and `node` images, with distro-packaged or checksum-verified database clients.

## 6. Submission steps

1. Resolve §3 (license, repository format, maintainer name).
2. Ship a few releases via `git tag vX.Y.Z && git push --tags` (the Release workflow publishes images); build adoption (README badges, a demo GIF, posts on r/selfhosted, Hacker News "Show HN", awesome-selfhosted listing).
3. Fork **docker-library/official-images**, then add `library/backuppilot` with the output of `./generate-stackbrew-library.sh`.
4. Fork **docker-library/docs**, copy `docs/official-image/backuppilot/` to `backuppilot/`, then run `./metadata.sh -w backuppilot` and `./markdownfmt.sh -d backuppilot` (fix any diff).
5. Open both PRs, linking each other; paste §5 into the library PR, and tick only the items you can answer in the checklist template (reviewers tick the rest).
6. Respond to review feedback. Typical asks: pin versions differently, simplify the entrypoint, adjust tags.
7. After the merge, `docker pull backuppilot` works. Keep `ashishg997/backuppilot` publishing in parallel for existing users, or deprecate it with a pointer.

## 7. Files prepared for the submission

```
generate-stackbrew-library.sh          → library/backuppilot (official-images PR)
docs/official-image/backuppilot/
  README-short.txt   (99 chars)
  content.md         ("What is BackupPilot?" / "How to use this image", %%IMAGE%% placeholders)
  github-repo
  license.md
  maintainer.md
  metadata.json      (databases-and-storage, security)
  logo.png           (512×512)
Dockerfile, docker-entrypoint.sh       (reviewed against §2)
SECURITY.md, CONTRIBUTING.md, CHANGELOG.md, VERSION
.github/workflows/ci.yml, release.yml
```
