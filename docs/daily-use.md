# Daily use

The menu has Home, Items, Purchases, Sales, Waste, Stocktakes and Reports. Under Settings it has Account, and for root also Users and Audit.

Dates and times show in your browser's time zone.

## Items

Open **Items** to browse, search and filter. Search matches the SKU and name. You can filter by category, include archived items, or show only items that are low on stock.

### Add or edit an item

Select **New item**. Name and SKU are required, and a SKU can belong to one item only. These are optional:

- **Unit**, which starts as `pcs`, and **Category**. Pick one already in use or type a new one.
- **Tags**, separated by commas. An item holds up to 20, each up to 50 characters.
- **Description**.
- **Listed price**, in the installation's currency. It needs the currency to be set first.
- **Low-stock threshold**. The item is marked **Low stock** when it has this many units or fewer, and **Out of stock** at zero.
- **Photo**, PNG, JPEG or WebP, up to 500 KiB. A photo chosen in the browser is shrunk before it uploads.

Open an item and select **Edit** to change it. To change the photo, use **Upload image**, **Replace image** or **Remove** on the item page.

Stock, stock value and average cost are not typed in. They follow the documents below.

### Archive an item

Items are archived, never deleted. An archived item is hidden from the list, can't be edited and can't be added to new documents. Select **Archive** on the item page, and **Unarchive** to bring it back.

## Documents

Purchases, sales, refunds, purchase returns, waste and stocktakes are all documents. Each has a number, a date, who made it, and a history. Each list can be searched and filtered, for example by item, user and dates.

Purchases, sales, waste and stocktakes share one form. Search for an item by SKU or name, or select the camera button to scan a barcode. Set the quantity on each line, then select **Save purchase**, **Save sale**, or **Save**. The form shows a running total.

### Purchases

Select **Purchases**, then **New purchase**. Each line has a quantity and a unit cost. You can add a supplier, a reference such as an invoice number, and a note. The form shows each item's average cost before and after.

### Sales

Select **Sales**, then **New sale**. Each line has a quantity and a unit price, which starts as the item's listed price. You can add a client, a reference and a note. A line can't take more than the stock on hand. The form says the most you can sell.

### Refunds

Open a sale and select **Refund**. Enter how many units to refund on at least one line. Refunded goods go back into stock. A voided sale can't be refunded.

### Purchase returns

Open a purchase and select **Return**. It works as a refund does, and the returned goods leave stock.

### Waste

Select **Waste**, then **New waste**. Enter the item and quantity written off, and a note saying why.

### Stocktakes

Select **Stocktakes**, then **New stocktake**. Each line shows the expected quantity. Enter the counted quantity, and the change is worked out. The cost box shows only where units were found. Leave it empty to value them at the average cost.

## Edit, void and restore

Open a document to see **Print**, **Edit**, **History** and **Void**.

- **Edit** changes the document. Refunds and returns can't be edited once voided, or once their sale or purchase is voided.
- **Void** undoes the document's effect on stock. A voided document can't be edited. Voiding a sale also voids its refunds, and voiding a purchase also voids its returns.
- **Restore** puts a voided purchase, sale, waste or stocktake back. Restoring a sale or purchase also restores the refunds or returns voided with it. A voided refund or return has no Restore button of its own.

When a change alters the cost of later documents, Invend first shows a confirmation page. It lists the later sales, waste and stocktakes that will be re-costed, and each affected item's average cost now and after. Select **Confirm** to go ahead, or **Cancel** to go back.

A sale's price never changes when it is re-costed. Only the cost of the goods does.

## History

Every item and document keeps its versions. Select **History** on an item or a document to see them, newest first, with who changed it, how, and what changed. Select **View version** to open a past version. Past versions are read-only, and you can print them.

## Receipts and printing

Every document page is a receipt. Select **Print** to print it. It prints at the width of 80 mm thermal paper. For 58 mm paper, add `?paper=58` to the receipt's address before you print.

## Item charts

An item page has **Figures over time**: charts of stock quantity, stock value, and price and cost per unit. Three controls above them change what you see:

- **Range**: 7d, 30d, 90d, 1y or All. The default is 90d.
- **Group by**: Each change, Day, Week, Month or Year.
- **View**: Recorded shows each change as entered. Corrected shows each document's current lines at its date.

The same figures are in tables under the charts. Lifetime totals and the stock movements are further down the page.

## The home page

Home shows:

- **Low stock**: items at or below their threshold, with a link to all of them.
- **Figures**: sales count, net sales, gross profit, net purchases and stock lost for today, 7 days and 30 days, plus the stock value now.
- **Net sales and gross profit**: a chart by day, with the average net sales a day.
- **Latest documents**.
