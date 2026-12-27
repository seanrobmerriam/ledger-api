# ledger-api

A double-entry ledger API in Go: accounts, transfers, holds and idempotency
keys, with money kept as integer minor units. It is small enough to read in
one sitting and strict about the rules a real ledger cannot break.

- Every transaction's entries sum to zero. Money moves; it is never created.
- Amounts are `int64` minor units. There are no floats, and the JSON parser
  rejects `4.5` or `"450"` as an amount.
- Customer accounts can never go below zero, including under concurrent load.
- Holds reserve money without moving it, then capture all or part of it.
- Retrying a request with the same `Idempotency-Key` never moves money twice.
- Entries are append-only, enforced by the database, not just the code.

The full contract is in [docs/API.md](docs/API.md).

## Run it

With Docker:

```sh
docker compose up --build
```

Or with Go 1.26+:

```sh
go run ./cmd/ledgerd                 # persists to ./ledger.db
go run ./cmd/ledgerd -db :memory:    # throwaway in-memory ledger
```

The server listens on `:8080`. `-addr` and `-db` (or `LEDGER_ADDR` and
`LEDGER_DB`) change the address and database file.

## Try it

`./scripts/demo.sh` runs the whole walkthrough below against a running server
and needs only `curl`. CI runs it against the Docker image on every push.

Open a funding account, which may go negative because money enters the
ledger through it, and a customer account:

```sh
curl -s -X POST localhost:8080/v1/accounts \
  -d '{"name":"Funding","currency":"USD","allow_negative":true}'
curl -s -X POST localhost:8080/v1/accounts \
  -d '{"name":"Alice","currency":"USD"}'
```

Top up Alice with $100.00. Run this twice: the second response carries
`Idempotent-Replayed: true` and the balance only moves once.

```sh
curl -si -X POST localhost:8080/v1/transfers \
  -H 'Idempotency-Key: top-up-1' \
  -d '{"from":"acct_FUNDING","to":"acct_ALICE","amount":10000,"currency":"USD"}'
```

Reserve $80.00, as a hotel does at check-in, then look at the balances:

```sh
curl -s -X POST localhost:8080/v1/holds \
  -d '{"from":"acct_ALICE","to":"acct_FUNDING","amount":8000,"currency":"USD","expires_in_seconds":86400}'
curl -s localhost:8080/v1/accounts/acct_ALICE
# {"posted":10000,"held":8000,"available":2000,...}
```

Try to spend the held money, then capture part of the hold:

```sh
curl -s -X POST localhost:8080/v1/transfers \
  -d '{"from":"acct_ALICE","to":"acct_FUNDING","amount":5000,"currency":"USD"}'
# {"status":422,"code":"insufficient_funds","detail":"account acct_ALICE has 2000 available, needs 5000",...}

curl -s -X POST localhost:8080/v1/holds/hold_ID/capture -d '{"amount":7250}'
curl -s "localhost:8080/v1/accounts/acct_ALICE/entries?limit=10"
```

## Design choices

**SQLite through a pure-Go driver** (`modernc.org/sqlite`). A reviewer can run
the service with one command and no database server, the binary stays static
for a distroless image, and the schema still gets real constraints, triggers
and transactions. The pool is limited to one connection, which serialises
writes and makes "check the balance, then post" atomic without row locks. With
Postgres I would keep the same `Tx` boundaries and lock the touched accounts
with `SELECT ... FOR UPDATE` in a consistent order to avoid deadlocks.

**The standard library router.** Go 1.22's `ServeMux` handles methods and path
parameters, so the only dependency is the SQLite driver.

**One posting function.** `post()` in `internal/ledger/transfers.go` is the
only code that writes entries. It checks that the legs balance, that every
account exists and shares the currency, that no balance overflows `int64`, and
that no customer account drops below its held amount, all before it writes.
Transfers and hold captures both go through it.

**A cached balance that is checked, not trusted.** `accounts.posted` is
updated in the same transaction as the entries, so reads are one row.
`CheckInvariants` recomputes everything from the entries (balanced
transactions, balances matching entries, holds matching their captures, no
overdrawn customer accounts) and runs after every test.

**Holds expire lazily.** An active hold past `expires_at` is reported as
`expired` and stops counting toward `held`. No background job means no window
where an expired hold still blocks money. Timestamps are stored fixed-width so
the expiry comparison is correct as a string comparison.

**Idempotency in the same transaction as the money.**
`ledger.Idempotent` looks up the key, runs the operation inside a savepoint
and stores the encoded response before committing. A crash cannot leave money
moved without the key recorded. A business rejection is rolled back to the
savepoint but still stored, so a retry gets the same `422`. An internal error
stores nothing, so a retry runs again. The fingerprint is a SHA-256 of method,
path and body; the same key with a different request gets
`idempotency_key_reuse`.

**Errors are RFC 9457 problem details** with a stable `code` field for
clients to switch on. Internal errors are logged and returned as a bare `500`.

## Tests

```sh
make test    # go test -race ./...
```

The suite is written test-first and covers each rule above, including:

- 16 goroutines transferring between four accounts, then checking that none
  went negative and the total is unchanged;
- 20 concurrent retries with one `Idempotency-Key` producing one transaction;
- direct `UPDATE` and `DELETE` on `entries` being refused by the database;
- `CheckInvariants` catching a drifted balance and a captured hold with no
  transaction, so the checker itself is tested;
- holds expiring under a fake clock.

## Layout

```
cmd/ledgerd/        server entry point and graceful shutdown
internal/ledger/    domain, SQLite storage, invariants, idempotency
internal/httpapi/   routes, JSON decoding, problem responses
docs/API.md         API contract
scripts/demo.sh     curl walkthrough
```

## What to change for production

This build is tuned for a reviewer running it on a laptop. Before it handled
real money, I would change these:

- **Storage:** move from SQLite to Postgres and drop the single-connection
  pool. Keep the same `Tx` boundaries, and lock the accounts a posting
  touches with `SELECT ... FOR UPDATE` in a fixed order (by id) so concurrent
  transfers cannot deadlock.
- **Schema migrations:** replace the `CREATE ... IF NOT EXISTS` schema with
  versioned migrations that run before the service starts.
- **Authentication:** require API keys or mTLS, and scope accounts and
  idempotency keys to the calling client, so one client's key can never
  replay another client's response.
- **Idempotency key retention:** prune stored keys older than the retry
  window (24 hours is common) on a schedule, instead of keeping them forever.
- **Amounts in JSON:** accept and return amounts as strings as well as
  numbers, because JavaScript clients lose precision above 2^53.
- **Pagination:** return opaque cursor tokens instead of raw entry ids.
- **Multi-leg transactions and currency conversion:** expose `post()` as a
  journal endpoint, and convert currencies through FX accounts rather than
  rejecting mixed-currency transfers.
- **Operations:** add request ids to logs, metrics on posting latency and
  rejection codes, request timeouts and rate limits, and run
  `CheckInvariants` on a schedule with an alert when it fails.
