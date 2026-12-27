# Ledger API specification

Version 1. All endpoints live under `/v1`, take and return JSON, and use
`application/problem+json` for errors.

## Principles

1. **Double entry.** Every movement of money is a *transaction* made of
   *entries*. Each entry moves a signed amount on one account, and the entries
   of a transaction always sum to zero. Money is never created or destroyed,
   only moved.
2. **Integer minor units.** Amounts are integers in the currency's minor unit
   (cents for USD, yen for JPY). There are no floats anywhere in the system.
3. **One currency per account.** An account holds a single ISO 4217 currency.
   A transfer between accounts of different currencies is rejected.
4. **Immutable history.** Entries are append-only. Corrections are new
   transactions, never edits.
5. **Idempotent writes.** Every `POST` accepts an `Idempotency-Key` header.
   Retrying a request with the same key returns the original response instead
   of moving money twice.
6. **Available versus posted.** Holds reserve funds without moving them.
   `posted` is the sum of entries; `available` is `posted` minus active holds.

## Resources

### Account

```json
{
  "id": "acct_01JH5Q9T6M8X3V2K7B4N0R1C2D",
  "name": "Alice wallet",
  "currency": "USD",
  "allow_negative": false,
  "posted": 12500,
  "held": 2000,
  "available": 10500,
  "created_at": "2026-12-26T17:30:00Z"
}
```

`allow_negative` lets an account go below zero. It is meant for system
accounts, such as a funding or settlement account that money enters the
ledger through. Customer accounts leave it `false`, and the ledger refuses any
transfer or hold that would take their `available` balance below zero.

### Transaction

```json
{
  "id": "txn_01JH5QB1W0Z9F8E7D6C5B4A3G2",
  "description": "Coffee",
  "currency": "USD",
  "entries": [
    { "account_id": "acct_alice", "amount": -450 },
    { "account_id": "acct_cafe",  "amount":  450 }
  ],
  "hold_id": null,
  "created_at": "2026-12-26T17:31:00Z"
}
```

### Hold

```json
{
  "id": "hold_01JH5QC9...",
  "source_account_id": "acct_alice",
  "destination_account_id": "acct_hotel",
  "currency": "USD",
  "amount": 20000,
  "status": "active",
  "captured_amount": 0,
  "expires_at": "2026-12-27T17:31:00Z",
  "transaction_id": null,
  "created_at": "2026-12-26T17:31:00Z"
}
```

`status` is one of `active`, `captured`, `released` or `expired`. A hold with
an `expires_at` in the past is reported as `expired` and no longer counts
against the available balance.

## Endpoints

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/healthz` | Liveness check |
| `POST` | `/v1/accounts` | Open an account |
| `GET` | `/v1/accounts/{id}` | Read an account and its balances |
| `GET` | `/v1/accounts/{id}/entries` | List an account's entries, newest first |
| `POST` | `/v1/transfers` | Move money from one account to another |
| `GET` | `/v1/transactions/{id}` | Read a transaction and its entries |
| `POST` | `/v1/holds` | Reserve funds on an account |
| `GET` | `/v1/holds/{id}` | Read a hold |
| `POST` | `/v1/holds/{id}/capture` | Turn all or part of a hold into a transfer |
| `POST` | `/v1/holds/{id}/release` | Cancel a hold and free the funds |

### `POST /v1/accounts`

```json
{ "name": "Alice wallet", "currency": "USD", "allow_negative": false }
```

Returns `201` with the account.

### `GET /v1/accounts/{id}/entries`

Query parameters: `limit` (1 to 100, default 25) and `after` (an entry id from
a previous page). The response is `{ "data": [...], "next": "<cursor>" }`, with
`next` empty on the last page. Each entry carries `id`, `transaction_id`,
`amount` and `created_at`.

### `POST /v1/transfers`

```json
{
  "from": "acct_alice",
  "to": "acct_cafe",
  "amount": 450,
  "currency": "USD",
  "description": "Coffee"
}
```

Returns `201` with the transaction. `amount` must be a positive integer, and
`currency` must match both accounts.

### `POST /v1/holds`

```json
{
  "from": "acct_alice",
  "to": "acct_hotel",
  "amount": 20000,
  "currency": "USD",
  "expires_in_seconds": 86400
}
```

Returns `201` with the hold. `expires_in_seconds` is optional; without it the
hold lasts until it is captured or released.

### `POST /v1/holds/{id}/capture`

```json
{ "amount": 18500 }
```

`amount` is optional and defaults to the full hold. It may be less than the
hold (the rest is released) but never more. Returns `201` with the
transaction. Only an `active` hold can be captured.

### `POST /v1/holds/{id}/release`

Empty body. Returns `200` with the hold in status `released`.

## Idempotency

Clients send `Idempotency-Key: <any string up to 255 characters>` on a `POST`.

| Situation | Result |
| --- | --- |
| First request with the key | Processed normally; the response is stored |
| Same key, same method, path and body | The stored status and body are returned with `Idempotent-Replayed: true` |
| Same key, different method, path or body | `422` with code `idempotency_key_reuse` |

The stored response and the money movement are written in the same database
transaction, so a crash can never leave money moved without the key recorded,
or the key recorded without the money moved. Failed validation (a `4xx`) is
stored too, so a retry gets the same answer.

## Errors

Errors follow RFC 9457:

```json
{
  "type": "https://ledger.example/errors/insufficient_funds",
  "title": "Insufficient funds",
  "status": 422,
  "code": "insufficient_funds",
  "detail": "account acct_alice has 300 available, transfer needs 450"
}
```

| Status | Code | When |
| --- | --- | --- |
| 400 | `invalid_request` | Malformed JSON or a field that fails validation |
| 404 | `not_found` | Unknown account, transaction or hold |
| 409 | `hold_not_active` | Capturing or releasing a hold that is not active |
| 422 | `insufficient_funds` | The source account's available balance is too low |
| 422 | `currency_mismatch` | Currency differs between the request and an account |
| 422 | `same_account` | A transfer or hold from an account to itself |
| 422 | `capture_exceeds_hold` | Capture amount is larger than the hold |
| 422 | `idempotency_key_reuse` | Key was used for a different request |
| 500 | `internal` | Anything unexpected; details are logged, not returned |
