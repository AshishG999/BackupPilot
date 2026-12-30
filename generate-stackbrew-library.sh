#!/usr/bin/env bash
# Prints the library definition file for docker-library/official-images
# (library/backuppilot). Usage: ./generate-stackbrew-library.sh > backuppilot
set -Eeuo pipefail
cd "$(dirname "$(readlink -f "$BASH_SOURCE")")"

version="$(< VERSION)"
# Bashbrew pins the exact commit that last touched the build context.
commit="$(git log -1 --format='format:%H' -- Dockerfile docker-entrypoint.sh VERSION go.mod go.sum cmd internal web)"
major="${version%%.*}"
minor="${version%.*}"

cat <<-EOH
	# this file is generated via https://github.com/AshishG999/BackupPilot/blob/$commit/generate-stackbrew-library.sh

	Maintainers: Ashish G <ashishgholap987@gmail.com> (@AshishG999)
	GitRepo: https://github.com/AshishG999/BackupPilot.git

	Tags: $version, $minor, $major, latest
	Architectures: amd64, arm64v8
	GitCommit: $commit
	Directory: .
EOH
