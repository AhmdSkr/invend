# Invend

A small inventory server. At this stage it starts, answers `/health` and logs every other request.

## Run

```sh
go run ./cmd/invend
curl http://localhost:8080/health
```

Commands:

| Command | What it does |
|---|---|
| `invend` | Serves until stopped with Ctrl+C or SIGTERM. Running requests get 25 seconds to finish, then are cut off; a second signal cuts them off at once. Exits 0 after a clean stop and 1 if requests were cut off |
| `invend version` | Prints the build's version |
| `invend healthcheck` | Asks `/health` on the configured host and port, through loopback if the host is an unspecified address such as `0.0.0.0`. Exits 0 if healthy and 1 if not |

## Configure

Everything is optional and set through the environment. A bad value stops startup with an error naming the variable.

| Variable | Default | Meaning |
|---|---|---|
| `INVEND_HOST` | `127.0.0.1` | IP address to listen on. The container image sets `0.0.0.0` |
| `INVEND_PORT` | `8080` | Port to listen on, 1 to 65535 |
| `INVEND_LOG_FORMAT` | `text` | Log format on stdout, `text` or `json` |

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
| `go run ./internal/tools/imagecheck` | `make image-check` | Builds the image and proves it boots, reports healthy, answers `/health` on a published port and can write to a new volume on `/data`, then removes everything it created |
| `sh scripts/lint.sh` | `make lint` | Runs a pinned shellcheck on `scripts/` in Docker |

`checkcommits` and `imagecheck` log to `dist/check-commits.log` and `dist/image-check.log`. `make check` and `make race` log to `dist/check.log` and `dist/race.log`; the scripts run directly only print.

`race.sh` keeps Go's caches in the Docker volumes `invend-go-mod` and `invend-go-build`. Removing them is safe and costs one slow run.

Windows can't deliver SIGTERM, so there the smoke test kills the server and skips the clean stop. `race.sh` runs that part locally, on Linux.

## Run with Compose

```sh
VERSION=$(git rev-parse --short HEAD) docker compose -f deploy/compose.yaml up -d --build
curl http://127.0.0.1:8080/health
docker compose -f deploy/compose.yaml stop
```

It listens on `127.0.0.1:8080` only and keeps its data in a named volume on `/data`.

## Licence

AGPL-3.0-only. See [LICENSE](LICENSE).
