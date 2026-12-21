# Developing

## Run

```sh
go run ./cmd/invend
curl http://localhost:8080/health
```

On first start, with no root account yet, the log shows a setup code. Open `/setup` in a browser and enter it to create root; the page shows root's key once.

Commands:

| Command | What it does |
|---|---|
| `invend` | Serves until stopped with Ctrl+C or SIGTERM. Running requests get 25 seconds to finish, then are cut off; a second signal cuts them off at once. Exits 0 after a clean stop and 1 if requests were cut off |
| `invend version` | Prints the build's version |
| `invend backup <file>` / `invend restore <file>` | See [Running Invend](running-invend.md#back-up) |
| `invend reset-key` | Gives root a new key, ends every root session and prints only the key. Safe while the server runs |
| `invend check-ledger` | Prints everything stored differently from what the documents give, then a summary. Exits 1 if there was anything. Only reads, so it can run beside a server |
| `invend healthcheck` | Asks `/health` on the configured host and port, through loopback if the host is an unspecified address such as `0.0.0.0`. Exits 0 if healthy and 1 if not |

## Build

Needs Go 1.27.3, which the `go` command downloads on first use.

```sh
go build -o dist/invend ./cmd/invend
go test ./...
```

## Checks

Logic lives in Go under `internal/tools`, which never ships in the binary. `scripts/` holds plain command sequences, run with `sh`. Tooling tests run only when `internal/tools` changed. The `Makefile` is a thin entry point to both.

| Command | `make` | What it does |
|---|---|---|
| `sh scripts/check.sh` | `make check` | gofmt, vet, tests, `go mod tidy`, then Linux builds for amd64, arm64, armv7 and armv6. The tests include a smoke test that builds the real binary, boots it and asks `/health` |
| `go run ./internal/tools/checkcommits [base]` | `make check-commits [BASE=commit]` | Runs each commit's own check on every commit from `base` to `HEAD`, stopping at the first failure. Without `base`, every commit not yet on `main`. Commits with no `scripts/check.sh` get build, vet and test |
| `sh scripts/race.sh` | `make race` | Runs the tests under the race detector in Docker, so no local C compiler is needed |
| `go run ./internal/tools/imagecheck` | `make image-check` | Builds the image and, with the compose file's read-only root and `/tmp`, proves it boots, reports healthy, answers `/health` on a published port, can write to a new volume on `/data`, keeps its database there across a restart, stops with exit code 0 rather than being killed, backs up while running, refuses to restore while running, and restores a backup copied out to the host and back in as the [restore steps](running-invend.md#restore) do. Then removes everything it created |
| `sh scripts/lint.sh` | `make lint` | Runs a pinned shellcheck on `scripts/` in Docker |
| `go run ./internal/tools/css build` | `make css` | Compiles `internal/web/style/input.css` into the committed `internal/web/static/app.css`, first fetching the pinned Tailwind and daisyUI into `.css-tools/`, each checked by SHA-256 |
| `go run ./internal/tools/css check` | `make css-check` | Fails if the committed `app.css` differs from a fresh build |
| `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/ ./cmd/invend` | `make build` | Builds a static binary for this machine into `dist/` |
| `docker build --build-arg VERSION=$(git rev-parse --short HEAD) --tag invend .` | `make image` | Builds the image as `invend`, versioned with the current commit |

CI runs on every push to `main`: `check.sh`, the stylesheet check, shellcheck, the race detector, `govulncheck` and the image check. Neither `check.sh` nor `checkcommits` runs the five after `check.sh`, so a commit can pass both and fail on `main`. To run them first: `make css-check`, `make lint`, `make race`, `go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...` and `make image-check`.

`checkcommits` and `imagecheck` log to `dist/check-commits.log` and `dist/image-check.log`. `make check` and `make race` log to `dist/check.log` and `dist/race.log`; the scripts run directly only print.

`race.sh` keeps Go's caches in the Docker volumes `invend-go-mod` and `invend-go-build`. Removing them is safe and costs one slow run.

Windows can't deliver SIGTERM, so there the smoke test kills the server and skips the clean stop. `race.sh` runs that part locally, on Linux.
