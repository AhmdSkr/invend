#!/bin/sh
# Runs everything a commit must pass to count as working: formatting, vet, tests
# (one of which boots the real binary), a tidy module and the Linux cross-builds.
# Commands in sequence only: anything needing cleanup or retries belongs in Go.
set -eu

CDPATH='' cd -- "$(dirname -- "$0")/.."

echo "== gofmt"
# The directories come from go list, not a walk of ".", so files Go ignores,
# such as anything under a hidden directory, can't fail the check.
unformatted=$(go list -f '{{.Dir}}' ./... | tr '\n' '\0' | xargs -0 gofmt -l)
test -z "$unformatted" || {
	printf 'Not formatted:\n%s\n' "$unformatted"
	exit 1
}

echo "== go vet"
go vet ./...

echo "== go test"
# -count=1 because a cached pass says nothing about this run.
# shellcheck disable=SC2046 # one package per word
go test -count=1 $(go list ./... | grep -v /internal/tools/)

echo "== tooling tests"
# Only when the tooling changed since the previous commit. With no previous
# commit to compare with, the diff fails and the tests run.
if git diff --quiet HEAD~1 -- internal/tools 2>/dev/null; then
	echo "tooling unchanged, skipped"
else
	go test -count=1 ./internal/tools/...
fi

echo "== go mod tidy"
# -diff reports without rewriting, so the check leaves the tree as it found it.
go mod tidy -diff

echo "== build linux"
# What releases ship: static, because the run image and the small boards have no
# libc to rely on. Each output stays in dist/ because go build then sees it is up
# to date and skips linking it again.
export GOOS=linux CGO_ENABLED=0
GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/linux-amd64/invend ./cmd/invend
GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o dist/linux-arm64/invend ./cmd/invend
GOARCH=arm GOARM=7 go build -trimpath -ldflags="-s -w" -o dist/linux-armv7/invend ./cmd/invend
GOARCH=arm GOARM=6 go build -trimpath -ldflags="-s -w" -o dist/linux-armv6/invend ./cmd/invend

echo "== all checks passed"
