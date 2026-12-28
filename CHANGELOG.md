# Changelog

All notable changes to Invend are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow [Semantic Versioning](https://semver.org/).

## [Unreleased]

Shipped in 0.1.0 but left out of its notes:

### Added

- **SKU tools.** The item form can make a random SKU or scan a barcode with the camera.

## [0.1.0] - 2026-12-27

The first release.

### Added

- **Items.** Items with tags, a photo, a listed price and a low-stock threshold. Items are archived, never deleted. The list can be searched and filtered, including by low stock. Photos chosen on a phone are shrunk in the browser before upload.
- **Purchases and sales.** Record purchases with a cart that searches by name or scans with the camera, and record sales. Stock, stock value and average cost follow every document. Receipts print at the width of thermal paper.
- **Refunds, purchase returns, waste and stocktakes.** Each is a costed document of its own.
- **Edit, void and restore.** Documents can be edited and voided, and later sales are re-costed. Purchases, sales, waste and stocktakes can be restored; a refund or purchase return comes back only with the sale or purchase it was voided with. Each document and item keeps a history of its versions.
- **Home page.** Items that are low on stock, figures for today and the last 7 and 30 days, a chart, and the latest documents.
- **Item charts.** Stock quantity, stock value, and price and cost over time.
- **Reports.** Profit, sales and purchases, stock movement, stock value, and losses, each with a period and a category filter, a print view, and download as CSV or XLSX. Items and document lines can be exported in full.
- **Users.** The root account is created on first run with a setup code shown in the log. Root adds users, each with their own key, and can end their access. Everyone manages their own key and sessions.
- **Audit log.** Root sees every user action and what it changed.
- **REST API.** Most of what the pages do is also served under `/api/v1` as JSON, with read-only and read-write API tokens, an OpenAPI description, and RFC 9457 errors.
- **Currency.** Root sets the currency for the whole installation.
- **Phone-friendly pages.** Pages and charts work on a phone, with an app icon and web manifest.
- **Commands.** `invend backup` and `invend restore` for the database, `invend reset-key` to give root a new key, `invend check-ledger` to compare stored stock and costs with the documents, `invend healthcheck` and `invend version`.
- **Deployment.** A Docker image, a compose file, and a systemd unit.

### Security

- Sign-in and setup attempts are throttled.
- Tokens are kept out of logs and paths.
- The server sets strict response headers, and the API sends no CORS headers.

[0.1.0]: https://github.com/AhmdSkr/invend/releases/tag/v0.1.0
