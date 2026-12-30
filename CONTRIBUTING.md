# Contributing to BackupPilot

Thanks for helping! Bug reports, feature ideas and pull requests are welcome.

## Reporting bugs
Open a [GitHub issue](https://github.com/AshishG999/BackupPilot/issues) with:
- the version (`docker run --rm ashishg997/backuppilot version`)
- the database engine and version, and the storage type
- the run log from **History & restore**, with any hostnames or keys removed

Security problems: see [SECURITY.md](SECURITY.md). Please don't report them in public issues.

## Development

```bash
# web UI (hot reload, proxies /api to :8080)
cd web && npm ci && npm run dev

# backend tests (no local Go needed)
docker run --rm -v "$PWD":/src -w /src golang:1.26-bookworm go test ./...

# full image + end-to-end tests against real databases
docker build -t backuppilot:latest .
docker compose -f test/docker-compose.e2e.yml up -d && python3 test/e2e.py
```

## Pull requests
- Keep changes focused; one feature or fix per PR.
- Run `gofmt`, `go vet ./...` and `go test ./...`. CI runs these and the end-to-end suite.
- Add or update tests for behaviour changes (retention and encryption logic especially).
- Update `CHANGELOG.md` under **Unreleased**.
- For Dockerfile changes, keep the [Docker Official Images guidelines](https://github.com/docker-library/official-images#review-guidelines): pin versions, verify every download, and keep `docker run <image> bash` working.

## Releasing (maintainers)
1. Update `VERSION`, the `BACKUPPILOT_VERSION` default in the `Dockerfile`, and `CHANGELOG.md`.
2. Commit, then tag: `git tag v1.2.3 && git push origin v1.2.3`.
3. The **Release** workflow publishes multi-arch images and a GitHub release.
4. Regenerate the official-images library file: `./generate-stackbrew-library.sh`.
