# Users and keys

Everyone signs in with a username and an access key. There is no password to choose: Invend makes the key, shows it once, and stores only a fingerprint of it. A lost key can't be shown again, only replaced.

## Root

Root is the first account, made during [setup](getting-started.md#create-the-root-account). Only root can:

- open **Users**, to add, rename, deactivate and reactivate users and issue them new keys
- open **Audit**
- change the currency on the `/currency` page

Root can't be renamed, deactivated or given a key from the Users page. Root replaces its own key on its Account page.

## Add a user

1. Open **Users**.
2. Enter a username, 1 to 32 letters, digits, dots, underscores or hyphens.
3. Select **Add User**.

Invend shows the new user's access key once, above the table, with a QR code and a **Copy** button. Give it to them. They sign in with their username and that key.

## Manage a user

The Users table has these actions for each user other than root:

| Action | What happens |
|---|---|
| Rename | Changes the username. |
| New key | The old key stops working, the user is signed out everywhere, and their API tokens are revoked. The new key is shown once. |
| Deactivate | The user is signed out everywhere, their API tokens are revoked, and they can't sign in. |
| Reactivate | The user gets a new key. Their old key and tokens stay invalid. |
| Tokens | Lists the user's API tokens, where root can revoke any of them. |

## Your account

Open **Account** in the menu.

### Sessions

Each device you are signed in on is a session. The table shows the device, when it started and when it was last used. Select **End** to sign one out, or **End all other sessions** to keep only this one. A session ends after 7 days without use, and after 30 days in all.

### Replace your key

Select **Replace key** and confirm. A new key is shown once, your current key stops working, and every other session ends. Your API tokens keep working.

### History

Your account page lists what you did and what others did to your account. Only you see it.

## API tokens

A token lets a program use Invend as you. See the [API](api.md) for how a program uses one.

1. On your Account page, find **API tokens**.
2. Enter a **Label** saying what the token is for.
3. Choose a **Scope**: **Read** or **Read and write**.
4. Choose when it expires: in 30, 90 or 365 days, or never.
5. Select **Make token**.

The token is shown once. Copy it now. It starts with `int_`.

A **Read** token can only read. A **Read and write** token can also create and change records. Either acts as you, with your access. A user can have up to 50 live tokens.

To stop a token, select **Revoke** beside it and confirm. It stops working at once. This can't be undone.

## The audit log

Root opens **Audit** to see every action, newest first. Each entry says who did it, when, what it changed, and how: through a session, with a token, from the command line, or during setup.

Filter by **User**, **Resource** and **ID**, then select **Filter**. Actions on documents, items, users, sessions, tokens and the currency are all recorded.

## Reset root's key

If root's key is lost, run this on the server. The command works while the server runs.

```sh
docker exec invend /invend reset-key
```

It prints a new key and nothing else, and ends every root session. Sign in with the new key. The reset is recorded in the audit log as done from the command line.

If there is no root account yet, the command says so. Open Invend in a browser and finish setup instead.
