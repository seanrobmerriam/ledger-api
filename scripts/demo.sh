#!/usr/bin/env bash
# Walks through the ledger API against a running server.
#   ./scripts/demo.sh                 # uses http://localhost:8080
#   LEDGER_URL=http://host:port ./scripts/demo.sh
set -euo pipefail

URL="${LEDGER_URL:-http://localhost:8080}"

step() { printf '\n\033[1m== %s\033[0m\n' "$*"; }
call() {
  local method=$1 path=$2 body=${3:-} key=${4:-}
  local args=(-sS -X "$method" "$URL$path" -H 'Content-Type: application/json')
  [[ -n $key ]] && args+=(-H "Idempotency-Key: $key")
  [[ -n $body ]] && args+=(-d "$body")
  printf '$ curl -X %s %s%s\n' "$method" "$path" "${key:+  (Idempotency-Key: $key)}" >&2
  curl "${args[@]}"
}
id_of() { grep -o '"id":"[^"]*"' | head -1 | cut -d'"' -f4; }

step "Open a funding account (allowed to go negative) and two customer accounts"
FUNDING=$(call POST /v1/accounts '{"name":"Funding","currency":"USD","allow_negative":true}' | id_of)
ALICE=$(call POST /v1/accounts '{"name":"Alice","currency":"USD"}' | id_of)
CAFE=$(call POST /v1/accounts '{"name":"Cafe","currency":"USD"}' | id_of)
echo "funding=$FUNDING alice=$ALICE cafe=$CAFE"

step "Top up Alice with \$100.00 (10000 cents), sent twice with one Idempotency-Key"
call POST /v1/transfers "{\"from\":\"$FUNDING\",\"to\":\"$ALICE\",\"amount\":10000,\"currency\":\"USD\",\"description\":\"Top up\"}" demo-top-up-$$
curl -sS -o /dev/null -D - -X POST "$URL/v1/transfers" -H 'Content-Type: application/json' \
  -H "Idempotency-Key: demo-top-up-$$" \
  -d "{\"from\":\"$FUNDING\",\"to\":\"$ALICE\",\"amount\":10000,\"currency\":\"USD\",\"description\":\"Top up\"}" \
  | grep -i '^idempotent-replayed'

step "Alice has 10000 posted: the retry did not move money twice"
call GET "/v1/accounts/$ALICE"

step "Alice buys a coffee for \$4.50"
call POST /v1/transfers "{\"from\":\"$ALICE\",\"to\":\"$CAFE\",\"amount\":450,\"currency\":\"USD\",\"description\":\"Coffee\"}"

step "Place a \$80.00 hold, as a hotel would at check-in"
HOLD=$(call POST /v1/holds "{\"from\":\"$ALICE\",\"to\":\"$CAFE\",\"amount\":8000,\"currency\":\"USD\",\"expires_in_seconds\":86400}" | id_of)
call GET "/v1/accounts/$ALICE"

step "Held money cannot be spent: a \$20.00 transfer fails with insufficient_funds"
call POST /v1/transfers "{\"from\":\"$ALICE\",\"to\":\"$CAFE\",\"amount\":2000,\"currency\":\"USD\"}" || true

step "Capture \$72.50 of the hold; the remaining \$7.50 is released"
call POST "/v1/holds/$HOLD/capture" '{"amount":7250}'
call GET "/v1/accounts/$ALICE"

step "Alice's entries, newest first"
call GET "/v1/accounts/$ALICE/entries?limit=10"
