# Running Invend

This page is for whoever runs the server. For the first start, see [Getting started](getting-started.md).

## Settings

Every setting is optional and set through the environment. A bad value stops startup with an error naming the variable.

| Variable | Default | Meaning |
|---|---|---|
| `INVEND_HOST` | `127.0.0.1` | IP address to listen on. The container image sets `0.0.0.0` |
| `INVEND_PORT` | `8080` | Port to listen on, 1 to 65535 |
| `INVEND_LOG_FORMAT` | `text` | Log format on stdout, `text` or `json` |
| `INVEND_DB_PATH` | `invend.db` | SQLite database file. The container image sets `/data/invend.db` |
| `INVEND_TRUSTED_PROXIES` | none | Comma-separated proxy addresses or CIDR ranges whose `X-Forwarded-For` names the client, for sign-in throttling. A tunnel on the same host means `127.0.0.1` |

The database is one SQLite file:

| Run as | Database |
|---|---|
| Binary | `invend.db` in the working directory, or `INVEND_DB_PATH` |
| Container | `/data/invend.db`, on the `data` volume |
| systemd (`deploy/invend.service`) | `/var/lib/invend/invend.db` |

## Docker

```sh
docker run -d --name invend --restart unless-stopped -p 127.0.0.1:8080:8080 -v invend-data:/data ahmdskr/invend
docker logs invend
```

It listens on `127.0.0.1:8080` only. To change a setting, add `-e NAME=value` to the `docker run` command.

### Update

Back up first. The server migrates the database when it starts.

```sh
docker pull ahmdskr/invend
docker stop invend && docker rm invend
docker run -d --name invend --restart unless-stopped -p 127.0.0.1:8080:8080 -v invend-data:/data ahmdskr/invend
```

Use the same volume, so the data stays.

## Docker Compose

From a clone of the repository:

```sh
VERSION=$(git rev-parse --short HEAD) docker compose -f deploy/compose.yaml up -d --build
curl http://127.0.0.1:8080/health
docker compose -f deploy/compose.yaml stop
```

It builds the image from the clone, listens on `127.0.0.1:8080` only, and keeps its data in a named volume `data` on `/data`.

## systemd

On the server, as root, with a Linux binary in `dist/invend`. `make build` on the server makes it, and `make check` leaves one per architecture in `dist/linux-<arch>/`.

```sh
useradd --system --home /var/lib/invend --shell /usr/sbin/nologin invend
install -m 0755 dist/invend /usr/local/bin/invend
install -m 0644 deploy/invend.service /etc/systemd/system/invend.service
systemctl daemon-reload
systemctl enable --now invend
journalctl -u invend
```

systemd creates `/var/lib/invend`, owned by `invend`, on first start. The log shows the first-run setup code. The unit drops every capability and limits system calls to those an ordinary service makes; `systemd-analyze security invend` lists what it allows.

## Put a reverse proxy in front

Invend listens on loopback by default and does not serve HTTPS itself. To reach it from other machines, put a reverse proxy or tunnel in front of it. Send API tokens only over HTTPS.

Set `INVEND_TRUSTED_PROXIES` to the proxy's address or range, so sign-in throttling sees each client's own address. Without it, the address of the connection is used, which is the proxy's. Only list proxies you control: their `X-Forwarded-For` is believed.

## Back up

`invend backup <file>` copies the database while the server runs. It refuses to overwrite a file and checks the copy before it finishes.

```sh
docker exec invend /invend backup /data/invend-2026-11-11.db
docker cp invend:/data/invend-2026-11-11.db .
```

With Compose:

```sh
docker compose -f deploy/compose.yaml exec invend /invend backup /data/invend-2026-11-11.db
docker compose -f deploy/compose.yaml cp invend:/data/invend-2026-11-11.db .
```

A backup left on the server's disk is lost with that disk. Copy every backup off the machine. Nothing deletes old backups.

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

## Restore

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

## Commands

| Command | What it does |
|---|---|
| `invend` | Serves until stopped with Ctrl+C or SIGTERM. Running requests get 25 seconds to finish, then are cut off |
| `invend version` | Prints the build's version |
| `invend backup <file>` | Copies the database. See above |
| `invend restore <file>` | Replaces the database. See above |
| `invend reset-key` | Gives root a new key, ends every root session and prints only the key. Safe while the server runs |
| `invend check-ledger` | Prints everything stored differently from what the documents give, then a summary. Exits 1 if there was anything. Only reads, so it can run beside a server |
| `invend healthcheck` | Asks `/health` on the configured host and port. Exits 0 if healthy and 1 if not |

In the container the command is `/invend`, for example:

```sh
docker exec invend /invend check-ledger
```

The image runs `invend healthcheck` itself every 30 seconds, so `docker ps` shows whether the server is healthy.
