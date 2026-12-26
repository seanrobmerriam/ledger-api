package httpapi_test

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/seanrobmerriam/ledger-api/internal/ledger"
)

func TestIdempotentTransferMovesMoneyOnce(t *testing.T) {
	c := newClient(t)
	funding := c.account("Funding", "USD", true)
	alice := c.account("Alice", "USD", false)
	body := map[string]any{"from": funding.ID, "to": alice.ID, "amount": 2_500, "currency": "USD"}

	first := c.do("POST", "/v1/transfers", body, "Idempotency-Key", "top-up-1")
	second := c.do("POST", "/v1/transfers", body, "Idempotency-Key", "top-up-1")

	if first.status != http.StatusCreated || second.status != http.StatusCreated {
		t.Fatalf("statuses %d and %d, want 201 twice", first.status, second.status)
	}
	if first.header.Get("Idempotent-Replayed") != "" || second.header.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("Idempotent-Replayed headers %q and %q", first.header.Get("Idempotent-Replayed"), second.header.Get("Idempotent-Replayed"))
	}
	if string(first.body) != string(second.body) {
		t.Fatalf("replayed body differs:\n%s\n%s", first.body, second.body)
	}
	var a ledger.Account
	c.do("GET", "/v1/accounts/"+alice.ID, nil).decode(t, &a)
	if a.Posted != 2_500 {
		t.Fatalf("alice posted = %d, want 2500", a.Posted)
	}
}

func TestIdempotencyKeyReuseIsRejected(t *testing.T) {
	c := newClient(t)
	funding := c.account("Funding", "USD", true)
	alice := c.account("Alice", "USD", false)

	c.do("POST", "/v1/transfers", map[string]any{"from": funding.ID, "to": alice.ID, "amount": 1, "currency": "USD"},
		"Idempotency-Key", "k")
	res := c.do("POST", "/v1/transfers", map[string]any{"from": funding.ID, "to": alice.ID, "amount": 2, "currency": "USD"},
		"Idempotency-Key", "k")
	wantProblem(t, res, http.StatusUnprocessableEntity, "idempotency_key_reuse")

	// The same key on a different endpoint is also a different request.
	res = c.do("POST", "/v1/accounts", map[string]any{"name": "x", "currency": "USD"}, "Idempotency-Key", "k")
	wantProblem(t, res, http.StatusUnprocessableEntity, "idempotency_key_reuse")
}

func TestRejectedRequestIsReplayedNotRetried(t *testing.T) {
	c := newClient(t)
	funding := c.account("Funding", "USD", true)
	alice := c.account("Alice", "USD", false)
	cafe := c.account("Cafe", "USD", false)
	spend := map[string]any{"from": alice.ID, "to": cafe.ID, "amount": 450, "currency": "USD"}

	wantProblem(t, c.do("POST", "/v1/transfers", spend, "Idempotency-Key", "coffee"),
		http.StatusUnprocessableEntity, "insufficient_funds")

	c.transfer(funding.ID, alice.ID, 1_000)

	res := c.do("POST", "/v1/transfers", spend, "Idempotency-Key", "coffee")
	wantProblem(t, res, http.StatusUnprocessableEntity, "insufficient_funds")
	if res.header.Get("Idempotent-Replayed") != "true" {
		t.Fatal("rejection was not replayed")
	}
}

func TestConcurrentRetriesMoveMoneyOnce(t *testing.T) {
	c := newClient(t)
	funding := c.account("Funding", "USD", true)
	alice := c.account("Alice", "USD", false)
	body := map[string]any{"from": funding.ID, "to": alice.ID, "amount": 100, "currency": "USD"}

	var wg sync.WaitGroup
	ids := make([]string, 20)
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res := c.do("POST", "/v1/transfers", body, "Idempotency-Key", "same-key")
			if res.status != http.StatusCreated {
				t.Errorf("status %d: %s", res.status, res.body)
				return
			}
			var txn ledger.Transaction
			res.decode(t, &txn)
			ids[i] = txn.ID
		}(i)
	}
	wg.Wait()

	for _, id := range ids {
		if id != ids[0] {
			t.Fatalf("got different transactions %s and %s for one key", ids[0], id)
		}
	}
	var a ledger.Account
	c.do("GET", "/v1/accounts/"+alice.ID, nil).decode(t, &a)
	if a.Posted != 100 {
		t.Fatalf("alice posted = %d, want 100", a.Posted)
	}
}

func TestIdempotencyKeyTooLong(t *testing.T) {
	c := newClient(t)
	res := c.do("POST", "/v1/accounts", map[string]any{"name": "x", "currency": "USD"},
		"Idempotency-Key", strings.Repeat("k", 256))
	wantProblem(t, res, http.StatusBadRequest, "invalid_request")
}

func TestIdempotentHoldCapture(t *testing.T) {
	c := newClient(t)
	funding := c.account("Funding", "USD", true)
	alice := c.account("Alice", "USD", false)
	c.transfer(funding.ID, alice.ID, 1_000)

	var h ledger.Hold
	c.do("POST", "/v1/holds", map[string]any{"from": alice.ID, "to": funding.ID, "amount": 600, "currency": "USD"}).decode(t, &h)

	first := c.do("POST", "/v1/holds/"+h.ID+"/capture", nil, "Idempotency-Key", "cap")
	second := c.do("POST", "/v1/holds/"+h.ID+"/capture", nil, "Idempotency-Key", "cap")
	if first.status != http.StatusCreated || second.status != http.StatusCreated || string(first.body) != string(second.body) {
		t.Fatalf("capture retry: %d %s / %d %s", first.status, first.body, second.status, second.body)
	}
}
