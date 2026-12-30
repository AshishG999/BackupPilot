#!/bin/sh
set -e

# Allow `docker run backuppilot serve`, `docker run backuppilot reset-password`,
# `docker run backuppilot --help` without typing the binary name.
case "$1" in
	-*|serve|reset-password|decrypt|healthcheck|version|help)
		set -- backuppilot "$@"
		;;
esac

# When started as root (the default), make sure the data/backup volumes are
# owned by the backuppilot user (fixes host bind mounts), then drop privileges.
# When started with --user (e.g. compose `user: "10001:10001"`), skip this.
if [ "$1" = 'backuppilot' ] && [ "$(id -u)" = '0' ]; then
	for dir in "${DATA_DIR:-/data}" "${BACKUP_ROOT:-/backups}"; do
		mkdir -p "$dir"
		find "$dir" -maxdepth 1 \! -user backuppilot -exec chown backuppilot:backuppilot '{}' + 2>/dev/null || \
			echo >&2 "warning: could not chown $dir (missing CAP_CHOWN?); run with --user 10001:10001 or fix ownership on the host"
	done
	chmod 0700 "${DATA_DIR:-/data}" 2>/dev/null || true
	exec setpriv --reuid=backuppilot --regid=backuppilot --init-groups "$@"
fi

exec "$@"
