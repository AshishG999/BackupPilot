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
| OSI-approved LICENSE file | ✅ done (MIT) |
| **Git repository object format** | ✅ standard SHA-1 (converted from SHA-256) |
| Maturity / adoption | ⏳ needs time: releases, users, issue activity |

## 1. NEW-IMAGE-CHECKLIST, item by item

| Checklist item | Status | Notes |
|---|---|---|
| Associated with or contacted upstream? | ✅ | We *are* upstream (project author maintains the image). |
| Available under an OSI-approved license? | ✅ | MIT (`LICENSE`). Bundled tools are OSI-licensed: PostgreSQL License, GPL-2.0 (MariaDB client), Apache-2.0 (MongoDB Database Tools). |
| Fits a common category ("service", "language stack", "base distribution")? | ✅ | "Service", like `ghost`, `nextcloud`, `matomo`. Docs categories: `databases-and-storage`, `security`. |
| Reasonably popular, or solves a particular use case well? | ⏳ | Strong use-case argument (see §5); popularity must be built first. |
| Docs PR exists? | ✅ ready | Files prepared in `docs/official-image/backuppilot/`; open together with the library PR. |
| Dockerization review (best practices, cache gotchas) | ✅ ready | See §2. |
| 2+ official-images maintainer reviews | ⏳ | Happens after submission. |
| Existing official images considered as a base? | ✅ | Built `FROM node`, `FROM golang`, runtime `FROM alpine:3.25` (all official). |
| `FROM scratch` tarball rules | n/a | |
| Passes current tests + simple new tests | ✅ expected | Image is a long-running service; `docker run backuppilot sh`, `--help`, `version` work. CI runs 47 end-to-end checks against real databases. |

## 2. Dockerfile review guidelines

| Guideline | How BackupPilot meets it |
|---|---|
| **Only official images** (no `# syntax=` frontend, no third-party bases) | `node:22-trixie-slim`, `golang:1.27-trixie` (build stages only), `alpine:3.25`. The `# syntax=` line and BuildKit cache mounts were removed. |
| **Verify every download** | PostgreSQL 14–16 source tarballs are verified by **SHA-256** (pinned in the `Dockerfile`) and compiled in a throwaway stage. Alpine packages are verified by apk signatures. MongoDB Database Tools are **built from source** at a pinned upstream commit (`99fd6bc7…`, checked with `git rev-parse`), Go modules verified by `go.sum`. |
| Signatures where published | Not applicable any more: no prebuilt binaries are downloaded. (MongoDB's `.deb` signing key `D4E45C29…1D925D5B` isn't published on any keyserver, which is one reason the tools are now built from source.) |
| **Repeatability**: pin the main software | App version via `BACKUPPILOT_VERSION`; `go.sum` and `package-lock.json` lock dependencies (`go mod verify`, `npm ci`); MongoDB tools pinned by version + commit, and their patched `golang.org/x` modules by exact version; PostgreSQL majors pinned. |
| **init / PID 1** | `tini` (Alpine package) is PID 1; it reaps the `pg_dump`/`mysqldump`/`mongodump` children and forwards signals. Clean stop measured at 0.2 s. |
| **Consistency**: `docker run image bash` | `ENTRYPOINT ["tini","--","docker-entrypoint.sh"]`, `CMD ["backuppilot"]`; the entrypoint runs any other command via `exec "$@"`. Subcommands work directly: `docker run backuppilot version`. |
| **Privileges** | Starts as root only to `chown` `/data` and `/backups`, then `su-exec` (the Alpine equivalent of `gosu`, as used by official Alpine variants) drops to UID 10001. `--user 10001:10001` is supported; never needs `--privileged`. |
| **Clarity**: logic in `RUN`, small entrypoint | The entrypoint is 25 lines (subcommand shortcut + ownership fix + privilege drop). |
| **Arch detection** | All Go binaries are cross-compiled with `TARGETARCH` (BuildKit) and fall back to a native build without it; no per-arch downloads remain. |
| **Cacheability**: specific `COPY` paths, stable layers first | User/group, then system packages, then DB clients, then the app binary. |
| Multi-arch | `Architectures: amd64, arm64v8` (subset of `alpine:3.25`). Go cross-compiles natively when built with BuildKit and falls back to a native build without it. |

## 3. Blockers that need your decision

### 3.1 License ✅ resolved
MIT, in `LICENSE`.

### 3.2 Git object format ✅ resolved
The repository was first created with Git's SHA-256 object format, which `bashbrew` (40-hex `GitCommit:`) and GitHub Actions `actions/checkout` don't support. It was recreated in the standard SHA-1 format with identical history.

### 3.3 Maintainer identity
The library file needs `Name <email> (@github)`. It currently says `Ashish G <ashishgholap987@gmail.com> (@AshishG999)`.
→ **Action:** confirm the full name to publish (edit `generate-stackbrew-library.sh`).

## 4. What reviewers will also look for (process, not code)

1. **Maintenance track record:** several tagged releases, timely updates when PostgreSQL, MongoDB tools or Alpine publish security fixes, and issues answered. Docker states: _"We expect and require a commitment to maintain your image (including and especially timely updates)."_
2. **Adoption signals:** GitHub stars, Docker Hub pulls of `ashishg997/backuppilot`, issues and discussions from real users. There's no published threshold, but brand-new single-author projects are commonly asked to wait.
3. **Security releases:** email `doi@docker.com` a few business days before a security fix, and title the PR `[security] …`.

## 5. Use-case argument for the PR description

> BackupPilot is a self-hosted backup manager for PostgreSQL, MySQL, MariaDB and MongoDB with a web UI. It fills a gap between single-engine tools (pgbackweb, postgres-backup-local) and env-var-only containers (db-backup): one small container (~8 MB RAM idle, SQLite state, no extra database), a 3-step setup, `pg_dump` 14–18 matched automatically to the server version, zero-temp-disk streaming to local/S3/GCS, retention that never removes the last good backup, and S3/GCS storage-class tiering. It's pure Go on top of official `alpine`, `golang` and `node` images, with distro-packaged or checksum-verified database clients, and ships with zero known CVEs.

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

## 8. Vulnerability scan (Docker Scout)

| Image | Critical | High | Medium | Low | Unspecified |
|---|---|---|---|---|---|
| `ashishg997/backuppilot:1.0.0` (Debian 12, MongoDB prebuilt tools) | 2 | 30 | 39 | 55 | 6 |
| `ashishg997/backuppilot:1.0.1` (Debian 13, tools built from source) | 2 | 5 | 16 | 36 | 3 |
| **`backuppilot:1.0.2`** (Alpine 3.25, no perl/Kerberos) | **0** | **0** | **0** | **0** | **0** |
| reference: official `debian:trixie-slim` | 2 | 1 | 10 | 66 | 9 |
| reference: official `postgres:18-trixie` | 12 | 57 | 75 | 139 | 9 |

1.0.1's remaining findings were all Debian packages with no Debian fix (perl-base criticals, krb5 via libpq, glibc, openldap, sqlite). Alpine 3.25 drops perl entirely and its `libpq` has no Kerberos dependency, so 1.0.2 scans clean.

