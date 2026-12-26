# ledger-api

A double-entry ledger API in Go: accounts, transfers, holds and idempotency
keys, with money kept as integer minor units.

The design is in [docs/API.md](docs/API.md). The code lands in small,
test-first slices.

```sh
make test   # run the test suite with the race detector
make run    # start the server on :8080
```
