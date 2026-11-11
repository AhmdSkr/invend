# Entry points only, one line each: the logic lives in Go under internal/tools and
# plain command sequences live in scripts/, so anything here also runs by hand.

.PHONY: check check-commits race lint build image image-check css css-check

# Keeps the output of a script that can run for minutes in dist/ as well as on
# screen. pipefail because a pipe otherwise reports tee's status, which would turn
# a failed check into a passing target. The Go tools keep their own logs.
LOGGED = bash -o pipefail -c "mkdir -p dist && sh scripts/$@.sh 2>&1 | tee -i dist/$@.log"

check race:
	$(LOGGED)

# Pass BASE=<commit> to start somewhere other than the branch's first commit.
check-commits:
	go run ./internal/tools/checkcommits $(BASE)

image-check:
	go run ./internal/tools/imagecheck

css:
	go run ./internal/tools/css build

css-check:
	go run ./internal/tools/css check

lint:
	sh scripts/lint.sh

# The trailing slash lets go name the file, with .exe where the platform needs it.
build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/ ./cmd/invend

image:
	docker build --build-arg VERSION=$$(git rev-parse --short HEAD) --tag invend .
