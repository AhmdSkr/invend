# Getting started

This page takes you from nothing to a first item in stock.

## Run Invend

Invend is published on Docker Hub as `ahmdskr/invend`, for linux/amd64.

```sh
docker run -d --name invend --restart unless-stopped -p 127.0.0.1:8080:8080 -v invend-data:/data ahmdskr/invend
docker logs invend
```

The server listens on `127.0.0.1:8080` only, so only the machine it runs on can reach it. To reach it from other machines, see [Running Invend](running-invend.md#put-a-reverse-proxy-in-front).

All data is one SQLite file on the `invend-data` volume. Keep the volume when you update or remove the container.

## Create the root account

With no root account yet, the log shows a setup code. The code is made again each time the server starts, until root exists.

1. Run `docker logs invend` and find the line that says no root account exists. The code is in `setup_code`.
2. Open <http://127.0.0.1:8080/setup>.
3. Enter the setup code.
4. Choose a username: 1 to 32 letters, digits, dots, underscores or hyphens.
5. Choose the currency prices are in. It is one currency for the whole installation.
6. Select **Create account**.

Invend signs you in and shows root's access key once, with a QR code and a **Copy** button. Copy the key somewhere safe. You sign in with it from now on. Select **Continue** when you have saved it.

If you lose the key, see [Reset root's key](users-and-keys.md#reset-roots-key).

Too many wrong setup codes in a row are refused for a while. The page says how long to wait.

## Sign in later

Open the address, enter your username and your access key, and select **Sign in**.

## Change the currency

Only root can change it, on the `/currency` page. You can change the symbol at any time. You cannot change the code once any price or cost is stored in it.

## Add your first item

1. Open **Items** in the menu and select **New item**.
2. Enter a name and a SKU. Both are required. The unit starts as `pcs`.
3. Optionally add a photo, a category, tags, a description, a listed price and a low-stock threshold.
4. Select **Create item**.

The item starts with no stock. Record a purchase to put stock on the shelf:

1. Open **Purchases** and select **New purchase**.
2. Search for the item by SKU or name and select it.
3. Enter the quantity and the unit cost.
4. Select **Save purchase**.

The item page now shows the quantity on hand and its stock value. Next, see [Daily use](daily-use.md).
