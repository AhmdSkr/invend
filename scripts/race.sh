#!/bin/sh
# Runs the tests under the race detector inside the Go image, because the
# detector needs cgo and so a C compiler, which a development machine may lack.
# This is also what runs the smoke test's clean SIGTERM stop on a Windows machine.
# Commands in sequence only: anything needing cleanup or retries belongs in Go.
set -eu

CDPATH='' cd -- "$(dirname -- "$0")/.."

# Git Bash would otherwise rewrite container paths such as /src into Windows paths.
export MSYS_NO_PATHCONV=1

echo "== go test -race"
# --pull missing fetches the image only if it isn't here yet. The named volumes
# keep Go's module and build caches between runs, so only what changed is compiled.
# The repository mount is read-only because tests have no business changing it.
# The image is pinned by digest because a tag can be moved.
# --init with TINI_KILL_PROCESS_GROUP passes a Ctrl+C on to every process in the
# container, not only the first, so it stops the tests rather than abandoning them.
# -json prints each test as it starts and ends, with the time, while the
# packages still run side by side; plain output waits for a whole package.
# Tests' temporary files stay in memory, so their database writes don't wait for
# the disk; exec because a test runs a binary it builds there. GOTMPDIR keeps
# Go's own build files out of memory.
# -gcflags builds SQLite and the libraries under it, all from modernc.org, without
# the detector: it is a database engine translated to Go, and checking its memory
# accesses took most of the run. Our own code is still checked. A race inside
# those libraries goes unreported.
# -timeout 60m leaves room beyond Go\'s default 10 minutes: under the detector a
# busy or slow machine runs the tests several times slower than a quiet one.
# -buildvcs=false because in CI the checkout belongs to another user than the
# container's, so git refuses to read it and the build fails; tests need no stamp.
# The packages are listed first so that a failed listing stops the run.
# shellcheck disable=SC2016 # expanded inside the container
docker run --rm --init --pull missing \
	--env TINI_KILL_PROCESS_GROUP=1 \
	--env CGO_ENABLED=1 \
	--env GOFLAGS=-buildvcs=false \
	--volume .:/src:ro \
	--volume invend-go-mod:/go/pkg/mod \
	--volume invend-go-build:/root/.cache/go-build \
	--tmpfs /testtmp:exec --env TMPDIR=/testtmp --env GOTMPDIR=/tmp \
	--workdir /src \
	golang:1.27.5@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a sh -c 'packages=$(go list ./... | grep -v /internal/tools/) || exit 1; go test -json -race -count=1 -timeout 60m -gcflags=modernc.org/...=-race=false $packages'

echo "== race check passed"
