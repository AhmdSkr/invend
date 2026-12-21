# Reports

Open **Reports** in the menu. The page lists the five reports and, under **Download**, two exports.

## Run a report

1. Select a report.
2. Set the options in the form above the table.
3. Select **Show**.

Every report shows a table with a totals row at the foot. Long tables are paged, and the totals cover all rows.

### Period

Reports with a period take **From** and **To**, both days included. With neither set, the period is the last 30 days ending today. A period can be at most 5 years. Quick links below the form set common periods: Today, Last 7 days, Last 30 days, This month, Last month and This year.

Days are counted in your browser's time zone, which the page shows under the form. If the browser's zone is not known, days are counted in UTC.

### Category

Most reports take a **Category**. It is matched exactly, capitals included. Leave it empty for all categories.

## The reports

| Report | What it shows | Group by | Period | Category |
|---|---|---|---|---|
| Profit | How much you earned on what you sold, after the cost of the goods. Columns: Sales, Net quantity, Net sales, Cost of what was sold, Gross profit, Margin | Day (default), Week, Month, Item, Category | Yes | Yes |
| Sales and purchases | What you sold and bought, in units and money | Day (default), Item | Yes | Yes |
| Stock movement | How each item's stock changed: Opening, Bought, Sold, Other, Closing. Has a **Search** box for SKU or name | None | Yes | Yes |
| Stock value | What the stock you hold now is worth, with the last movement | Item (default), Category | No | Yes |
| Losses | What was wasted and what stocktakes found missing or extra | Day (default), Item | Yes | Yes |

On the Profit report grouped by item or category, a sale of several lines counts once in the totals. The Sales count can then be less than the rows add up to.

If a report's options can't be read, the page lists each problem and shows no table. A date is written `YYYY-MM-DD`.

## Download and print a report

Above the table:

- **CSV** downloads the whole report as a CSV file.
- **Excel** downloads it as an XLSX file.
- **Print** opens a print view without the menu. It holds up to 2000 rows and says when it was cut.

A downloaded report is the whole report, not just the page you are on. A file holds at most 100,000 rows. Past that, narrow the period or the filters.

## Export items and lines

Under **Download** on the Reports page:

- **Download items (CSV)** has one row for every item, archived ones included: ID, SKU, name, description, unit, category, tags, selling price, currency, low-stock threshold, archived date, created, updated, stock and stock value.
- **Download lines (CSV)** has every line of every document in a period, voided ones marked. Set **From** and **To** first. The period follows the same rules as a report's. Columns: kind, document, line, date, SKU, item, quantity, expected, unit amount, line total and voided.

These two exports are CSV files only. Program access to the same data, with XLSX as well, is in the [API](api.md).
