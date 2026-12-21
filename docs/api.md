# API

Most of what the pages do is also served as JSON under `/api/v1`. The API's own description, in OpenAPI format, is the full reference: every path, field, filter and status code. This page covers what you need to start.

```sh
curl http://127.0.0.1:8080/api/v1/openapi.json
```

That is the only request that needs no token. Replace the address with yours in the examples below. Over a network, use HTTPS: never send a token over plain HTTP.

## Tokens and scopes

Make a token on your Account page. See [API tokens](users-and-keys.md#api-tokens). A token starts with `int_`, followed by 64 hex characters, and acts as the user who made it.

- A **read** token can only read.
- A **read-write** token can also create and change records. Any request other than `GET` and `HEAD` needs it. With a read token, such a request gets 403.

A revoked token, an expired token and a deactivated user's token all stop working on the next request.

Paths for root only (`/users`, `/audit`) answer 404 to any other user's token, as an unknown path does.

## Send the token

Send it in the `Authorization` header:

```sh
curl -H "Authorization: Bearer int_..." http://127.0.0.1:8080/api/v1/me
```

A token in the query string or in a path is refused, even with a good header, so a leaking client shows up at once. A missing or bad token gets 401.

## Requests and answers

- A body must be `Content-Type: application/json`, hold one JSON value with no unknown fields, and be at most 1 MB.
- Money is a decimal string in the currency, like `"12.50"`. Times are RFC 3339 in UTC.
- A created record answers 201.
- Changing a record with `PATCH` or `PUT`, or voiding or restoring it, needs an `If-Match` header holding the `ETag` you read it with. Without one the answer is 428. If the record changed since, it is 412.
- Creating a document accepts an optional `Idempotency-Key` header, 1 to 64 visible characters. Sending the same request again with the same key answers as the first did and records nothing.

## Errors

Errors are `application/problem+json`, as RFC 9457 describes:

```json
{"type":"about:blank","title":"Not Found","status":404,"detail":"There is nothing at this path."}
```

A refused request has an `errors` list with a `pointer` to each refused field or line, such as `/sku`, and a `detail`. An unknown path is 404. A known path with the wrong method is 405 with an `Allow` header.

## Paging

Lists take `limit`, from 1 to 100 with a default of 50, and `cursor`. A page looks like this:

```json
{"items":[],"next":"/api/v1/items?cursor=Mg"}
```

`next` is the path and query of the following page. It is absent on the last page. Treat the cursor as opaque, and follow `next`.

## Examples

Who am I:

```sh
curl -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8080/api/v1/me
```

List items that are low on stock:

```sh
curl -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:8080/api/v1/items?low_stock=true"
```

Create an item, with a read-write token:

```sh
curl -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"sku":"KTL-001","name":"Electric kettle","unit":"pcs","selling_price":"29.90"}' \
  http://127.0.0.1:8080/api/v1/items
```

Change an item. Read it first with `-i` to see its `ETag`, then send that value in `If-Match`:

```sh
curl -i -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8080/api/v1/items/1
curl -X PATCH -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -H 'If-Match: "1"' -d '{"low_stock_threshold":5}' http://127.0.0.1:8080/api/v1/items/1
```

Record a sale. A currency must be set, and the item needs the stock:

```sh
curl -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -H "Idempotency-Key: sale-2026-12-21-001" \
  -d '{"lines":[{"item_id":1,"quantity":2,"unit_price":"29.90"}]}' \
  http://127.0.0.1:8080/api/v1/sales
```

Download a report or the document lines as a file. `format` is `csv` or `xlsx`:

```sh
curl -H "Authorization: Bearer $TOKEN" -o profit.xlsx \
  "http://127.0.0.1:8080/api/v1/reports/profit?from=2026-12-01&to=2026-12-31&format=xlsx"
curl -H "Authorization: Bearer $TOKEN" -o lines.csv \
  "http://127.0.0.1:8080/api/v1/export/lines?from=2026-12-01&to=2026-12-31"
```

Reports and exports take a `tz` parameter, an IANA time zone name such as `Europe/Berlin`. Without it, days are counted in UTC.
