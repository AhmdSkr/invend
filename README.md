# Invend

A small inventory server. So far it has the root account and nothing else: first-run setup, sign-in with a key, and sessions the account can see and end. There is no inventory yet.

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
| `invend backup <file>` / `invend restore <file>` | See [Storage](#storage) |
| `invend reset-key` | Gives root a new key, ends every root session and prints only the key. Safe while the server runs |
| `invend healthcheck` | Asks `/health` on the configured host and port, through loopback if the host is an unspecified address such as `0.0.0.0`. Exits 0 if healthy and 1 if not |

## Configure

Everything is optional and set through the environment. A bad value stops startup with an error naming the variable.

| Variable | Default | Meaning |
|---|---|---|
| `INVEND_HOST` | `127.0.0.1` | IP address to listen on. The container image sets `0.0.0.0` |
| `INVEND_PORT` | `8080` | Port to listen on, 1 to 65535 |
| `INVEND_LOG_FORMAT` | `text` | Log format on stdout, `text` or `json` |
| `INVEND_DB_PATH` | `invend.db` | SQLite database file. The container image sets `/data/invend.db` |
| `INVEND_TRUSTED_PROXIES` | none | Comma-separated proxy addresses or CIDR ranges whose `X-Forwarded-For` names the client, for sign-in throttling. A tunnel on the same host means `127.0.0.1` |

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
| `go run ./internal/tools/imagecheck` | `make image-check` | Builds the image and, with the compose file's read-only root and `/tmp`, proves it boots, reports healthy, answers `/health` on a published port, can write to a new volume on `/data`, keeps its database there across a restart, stops with exit code 0 rather than being killed, backs up while running, refuses to restore while running, and restores a backup copied out to the host and back in as the restore steps below do. Then removes everything it created |
| `sh scripts/lint.sh` | `make lint` | Runs a pinned shellcheck on `scripts/` in Docker |
| `go run ./internal/tools/css build` | `make css` | Compiles `internal/web/style/input.css` into the committed `internal/web/static/app.css`, first fetching the pinned Tailwind and daisyUI into `.css-tools/`, each checked by SHA-256 |
| `go run ./internal/tools/css check` | `make css-check` | Fails if the committed `app.css` differs from a fresh build |
| `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/ ./cmd/invend` | `make build` | Builds a static binary for this machine into `dist/` |
| `docker build --build-arg VERSION=$(git rev-parse --short HEAD) --tag invend .` | `make image` | Builds the image as `invend`, versioned with the current commit |

CI runs on every push to `main`: `check.sh`, the stylesheet check, shellcheck, the race detector, `govulncheck` and the image check. Neither `check.sh` nor `checkcommits` runs the five after `check.sh`, so a commit can pass both and fail on `main`. To run them first: `make css-check`, `make lint`, `make race`, `go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...` and `make image-check`.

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

## Run with systemd

On the server, as root, with a Linux binary in `dist/invend`: `make build` on the server makes it, and `make check` leaves one per architecture in `dist/linux-<arch>/`.

```sh
useradd --system --home /var/lib/invend --shell /usr/sbin/nologin invend
install -m 0755 dist/invend /usr/local/bin/invend
install -m 0644 deploy/invend.service /etc/systemd/system/invend.service
systemctl daemon-reload
systemctl enable --now invend
journalctl -u invend
```

systemd creates `/var/lib/invend`, owned by `invend`, on first start. The log shows the first-run setup code. The unit drops every capability and limits system calls to those an ordinary service makes; `systemd-analyze security invend` lists what it allows.

## Storage

The database is one SQLite file:

| Run as | Database |
|---|---|
| Binary | `invend.db` in the working directory, or `INVEND_DB_PATH` |
| Container | `/data/invend.db`, on the `data` volume |
| systemd (`deploy/invend.service`) | `/var/lib/invend/invend.db` |

### Back up

`invend backup <file>` copies the database while the server runs. It refuses to overwrite a file and checks the copy before finishing.

```sh
docker compose -f deploy/compose.yaml exec invend /invend backup /data/invend-2026-11-11.db
docker compose -f deploy/compose.yaml cp invend:/data/invend-2026-11-11.db .
```

A backup left on the server's disk is lost with that disk. Copy every backup off the machine.

A daily backup under systemd, in `/etc/systemd/system/invend-backup.service`:

```ini
[Unit]
Description=Back up the Invend database

[Service]
Type=oneshot
User=invend
Group=invend
UMask=0077
StateDirectory=invend/backups
Environment=INVEND_DB_PATH=/var/lib/invend/invend.db
ExecStart=/bin/sh -c 'exec /usr/local/bin/invend backup /var/lib/invend/backups/invend-$$(date -u +%%Y-%%m-%%dT%%H%%M%%SZ).db'
```

and `/etc/systemd/system/invend-backup.timer`:

```ini
[Unit]
Description=Back up the Invend database daily

[Timer]
OnCalendar=daily
Persistent=true

[Install]
WantedBy=timers.target
```

Enable it with `systemctl enable --now invend-backup.timer`. Nothing deletes old backups.

### Restore

Restore refuses while anything has the database open, so stop the server first. A backup from an older version migrates when the server next starts. The database being replaced is kept beside it as `<db>.before-restore-<UTC time>`.

systemd:

```sh
systemctl stop invend
sudo -u invend INVEND_DB_PATH=/var/lib/invend/invend.db /usr/local/bin/invend restore /var/lib/invend/backups/<file>
systemctl start invend
```

Compose:

```sh
docker compose -f deploy/compose.yaml stop invend
docker compose -f deploy/compose.yaml cp --archive ./<file> invend:/data/<file>
docker compose -f deploy/compose.yaml run --rm invend restore /data/<file>
docker compose -f deploy/compose.yaml start invend
```

`--archive` gives the copy to the image's user, uid 65532. Without it the copy belongs to root, and a backup is readable only by its owner, so restore can't open it.

## Licence

AGPL-3.0-only. See [LICENSE](LICENSE).
