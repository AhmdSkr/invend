# Troubleshooting

## I lost root's key

Run this on the server. It works while the server runs.

```sh
docker exec invend /invend reset-key
```

It prints a new key and ends every root session. If it says there is no root account yet, finish [setup](getting-started.md#create-the-root-account) in the browser instead.

For a binary or systemd install, run `invend reset-key` with the same `INVEND_DB_PATH` the server uses. If the path is wrong, the command reports a missing file.

## I lost another user's key

Root opens **Users** and selects **New key** for that user. See [Manage a user](users-and-keys.md#manage-a-user).

## I can't find the setup code

The code is made when the server starts, kept in memory, and logged. Read the log with `docker logs invend`, or `journalctl -u invend` under systemd. After a restart, the old code no longer works: use the newest one in the log. Once root exists, `/setup` sends you to the home page.

## "Wrong setup code."

Check you copied the whole code from the newest start in the log. The username and currency are checked first, so a mistake in them does not count as a wrong guess.

## "Too many attempts. Try again in ..."

Sign-in and setup attempts are throttled. Wait for the time the message gives. Behind a reverse proxy, set `INVEND_TRUSTED_PROXIES`, so one client's mistakes don't count against every client. See [Put a reverse proxy in front](running-invend.md#put-a-reverse-proxy-in-front).

## "Wrong username or key."

Sign in with your username and the access key, not a password. If the key is lost, ask root for a new one. A deactivated user can't sign in until root reactivates them.

## The server won't start

- A setting is wrong. The message names the variable, for example `INVEND_PORT must be a port number between 1 and 65535`. See [Settings](running-invend.md#settings).
- The port is in use. The log shows `server failed` with the listen error. Stop what uses the port, set another `INVEND_PORT`, or publish another host port with `-p 127.0.0.1:<port>:8080` in Docker.

## I can't open Invend from another machine

By default it listens on `127.0.0.1` only. Put a reverse proxy or tunnel in front of it. See [Running Invend](running-invend.md#put-a-reverse-proxy-in-front).

## Restore says the database is in use

Restore refuses while anything has the database open, with `database is in use; stop the server first`. Stop the server, then restore. See [Restore](running-invend.md#restore).

## Restore can't open the backup (Compose)

If you copied the backup into the volume without `--archive`, it belongs to root and the image's user can't read it. Copy it again with `cp --archive`, as in [Restore](running-invend.md#restore).

## Restore refuses the backup

It refuses a backup that is damaged, is not an Invend database, was made by a newer version of Invend, or has a `-wal` or `-shm` file beside it. Restore copies only the main file, so use a file made by `invend backup`.

## Backup says the target already exists

`invend backup` never overwrites a file. Choose a new file name, for example one with the date in it.

## No price can be entered

No currency is set. Root opens `/currency` and chooses one. Items and documents can't take prices until then.

## "That SKU is taken"

Another item already has this SKU. SKUs are unique, capitals ignored.

## A sale line is over the stock

A sale can't take more than the item has. The line says the most you can sell. Record a purchase first, or lower the quantity.

## An item can't be edited or added to a document

It is archived. Open it and select **Unarchive**.

## An image is refused

A photo must be PNG, JPEG or WebP, up to 500 KiB. Pictures chosen in the browser are shrunk first. If that fails, the page warns you before upload.

## A document can't be edited

A voided document can't be edited, and a refund or return can't be edited while its sale or purchase is voided. Restore the sale or purchase first, or record a new document.

## The API answers 401, 403 or 404

- 401: the token is missing, wrong, revoked or expired, or the header is not `Authorization: Bearer <token>`. A token in the query string is refused too.
- 403: the token is read-only and the request changes data. Make a read-write token.
- 404 on `/users` or `/audit`: only root's token can see them.

See the [API](api.md).

## The ledger check reports mismatches

`invend check-ledger` prints each item whose stored stock, value or cost differs from what its documents give, then a summary, and exits 1. It only reads.
