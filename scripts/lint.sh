#!/bin/sh
# Lints the shell scripts with a pinned shellcheck, in Docker so that CI and every
# machine run the same version. The digest is there because a tag can be moved.
# Commands in sequence only: anything needing cleanup or retries belongs in Go.
set -eu

CDPATH='' cd -- "$(dirname -- "$0")/.."

# Git Bash would otherwise rewrite container paths such as /mnt into Windows paths.
export MSYS_NO_PATHCONV=1

echo "== shellcheck"
docker run --rm --pull missing --volume .:/mnt:ro --workdir /mnt \
	koalaman/shellcheck:v0.11.0@sha256:61862eba1fcf09a484ebcc6feea46f1782532571a34ed51fedf90dd25f925a8d \
	scripts/*.sh

echo "== lint passed"
