<p align="center">
  <img src="internal/web/static/logo.png" alt="Invend logo" width="280">
</p>

<p align="center">
  <strong>Know what is on the shelf, what it cost, and what it earned.</strong>
</p>

<p align="center">
  <a href="https://github.com/AhmdSkr/invend/actions/workflows/ci.yml"><img src="https://github.com/AhmdSkr/invend/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI status"></a>
  <a href="https://github.com/AhmdSkr/invend/releases/latest"><img src="https://img.shields.io/github/v/release/AhmdSkr/invend" alt="Latest release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/AhmdSkr/invend" alt="License"></a>
</p>

Invend is inventory and sales software for a small shop. Record what you buy and what you sell, and it keeps count of your stock, its value and your profit. It runs on your own machine as one server with one data file, and you use it in a browser, on a desktop or a phone.

<p align="center">
  <img src="docs/images/home.png" alt="The Invend home page: low-stock items, figures for today, 7 and 30 days, a sales and profit chart, and the latest documents" width="800">
  <br>
  <em>The home page: what is running low, recent figures, and the latest documents.</em>
</p>

## What you get

**Items with photos and low-stock marks.** Give each item a photo, a price and a low-stock threshold, then search and filter the list.

<p align="center">
  <img src="docs/images/items.png" alt="The items list with photos, categories and prices, and a Low stock mark on two items" width="700">
</p>

**Selling with a cart.** Search by name or scan with the camera, add lines, and save the sale. Stock and cost follow every document, and receipts print at the width of thermal paper.

<p align="center">
  <img src="docs/images/new-sale.png" alt="The new sale page with three lines in the cart and a total" width="700">
</p>

**Refunds, returns, waste and stocktakes.** Each is a document of its own. Documents can be edited and voided, and every item and document keeps its history.

**Stock, value and price charts.** See how an item's stock, stock value, price and cost moved over time.

<p align="center">
  <img src="docs/images/item-chart.png" alt="An item page with stock quantity, stock value, and price and cost charts" width="700">
</p>

**Profit and other reports.** Profit, sales and purchases, stock movement, stock value and losses, for any period. Download as CSV or Excel, or print.

<p align="center">
  <img src="docs/images/report-profit.png" alt="The profit report by day, with period filters and CSV, Excel and Print buttons" width="700">
</p>

**Works on a phone.** The pages and charts fit a small screen.

<p align="center">
  <img src="docs/images/home-phone.png" alt="The home page on a phone" width="260">
</p>

**Several users and an audit log.** The root account adds users, each with their own key, and sees what every user did.

<p align="center">
  <img src="docs/images/users.png" alt="The users page listing the root account and one other user, with actions to rename, issue a new key or deactivate" width="700">
</p>

## Try it in a minute

Invend is published on Docker Hub as `ahmdskr/invend`, for linux/amd64.

```sh
docker run -d --name invend --restart unless-stopped -p 127.0.0.1:8080:8080 -v invend-data:/data ahmdskr/invend
docker logs invend
```

1. Read the setup code in the log.
2. Open <http://127.0.0.1:8080/setup> and enter the code. The form also asks for a username and the currency.
3. Copy the key shown once. You sign in with it.

Then add your first item and record a purchase: see [Getting started](docs/getting-started.md).

## Your data

Everything is one file on a Docker volume. Back it up while the server runs:

```sh
docker exec invend /invend backup /data/invend-2026-11-11.db
docker cp invend:/data/invend-2026-11-11.db .
```

For restore, Compose and systemd, see [Running Invend](docs/running-invend.md).

## Documentation

- [Getting started](docs/getting-started.md)
- [Daily use](docs/daily-use.md)
- [Reports](docs/reports.md)
- [Users and keys](docs/users-and-keys.md)
- [Running Invend](docs/running-invend.md)
- [Developing](docs/development.md)
- [Troubleshooting](docs/troubleshooting.md)

Most of what the pages do is also available through a REST API: see [API](docs/api.md).

## Licence

AGPL-3.0-only. See [LICENSE](LICENSE).
