# stockroom

Tracks free stock per SKU for one warehouse. An order places a hold on
stock, and the hold is then shipped or cancelled. Holds nobody ships are
swept after a fixed time, and their stock is free again.

| Request | Effect |
|---|---|
| `POST /receipts` `{"sku":"A-100","qty":10}` | add received stock |
| `POST /holds` `{"sku":"A-100","qty":2}` | set stock aside, returns the hold |
| `POST /holds/{id}/ship` | the held stock left the building |
| `DELETE /holds/{id}` | give the held stock back |
| `GET /stock/{sku}` | free stock |
| `GET /reorder` | SKUs to buy, and how many |

A hold can be shipped or cancelled until the sweep removes it, even if it
is a little past its expiry time.

Every change is appended to the journal before the request succeeds. The
journal is an audit log for the warehouse office. A crash or a full disk
can leave a cut-off line in it, which ends with `cut` or has no newline;
readers skip it. It is not replayed: on
start there are no holds, and the purchasing system posts the counted
stock as receipts. Hold IDs are random, so an ID from before a restart
never names a newer hold.

Run it with `go run ./cmd/stockroomd -journal stock.log`, and the tests
with `go test ./...`. Requests are tested over HTTP in `integration/`.
