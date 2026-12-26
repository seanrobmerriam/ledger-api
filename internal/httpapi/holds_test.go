package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/seanrobmerriam/ledger-api/internal/ledger"
)

func TestHoldCaptureFlow(t *testing.T) {
	c := newClient(t)
	funding := c.account("Funding", "USD", true)
	alice := c.account("Alice", "USD", false)
	hotel := c.account("Hotel", "USD", false)
	c.transfer(funding.ID, alice.ID, 30_000)

	res := c.do("POST", "/v1/holds", map[string]any{
		"from": alice.ID, "to": hotel.ID, "amount": 20_000, "currency": "USD", "expires_in_seconds": 86400,
	})
	if res.status != http.StatusCreated {
		t.Fatalf("create hold: %d %s", res.status, res.body)
	}
	var h ledger.Hold
	res.decode(t, &h)
	if h.Status != ledger.HoldActive || h.ExpiresAt == nil {
		t.Fatalf("hold = %+v", h)
	}

	var a ledger.Account
	c.do("GET", "/v1/accounts/"+alice.ID, nil).decode(t, &a)
	if a.Held != 20_000 || a.Available != 10_000 {
		t.Fatalf("alice = %+v", a)
	}

	wantProblem(t, c.do("POST", "/v1/holds/"+h.ID+"/capture", map[string]any{"amount": 25_000}),
		http.StatusUnprocessableEntity, "capture_exceeds_hold")

	res = c.do("POST", "/v1/holds/"+h.ID+"/capture", map[string]any{"amount": 18_500})
	if res.status != http.StatusCreated {
		t.Fatalf("capture: %d %s", res.status, res.body)
	}
	var txn ledger.Transaction
	res.decode(t, &txn)
	if txn.HoldID == nil || *txn.HoldID != h.ID {
		t.Fatalf("transaction = %+v", txn)
	}

	c.do("GET", "/v1/accounts/"+alice.ID, nil).decode(t, &a)
	if a.Posted != 11_500 || a.Held != 0 || a.Available != 11_500 {
		t.Fatalf("alice after capture = %+v", a)
	}

	res = c.do("GET", "/v1/holds/"+h.ID, nil)
	res.decode(t, &h)
	if h.Status != ledger.HoldCaptured || h.CapturedAmount != 18_500 {
		t.Fatalf("hold after capture = %+v", h)
	}

	wantProblem(t, c.do("POST", "/v1/holds/"+h.ID+"/release", nil), http.StatusConflict, "hold_not_active")
	wantProblem(t, c.do("GET", "/v1/holds/hold_missing", nil), http.StatusNotFound, "not_found")
}

func TestHoldCaptureWithEmptyBodyTakesFullAmount(t *testing.T) {
	c := newClient(t)
	funding := c.account("Funding", "USD", true)
	alice := c.account("Alice", "USD", false)
	c.transfer(funding.ID, alice.ID, 500)

	var h ledger.Hold
	c.do("POST", "/v1/holds", map[string]any{
		"from": alice.ID, "to": funding.ID, "amount": 500, "currency": "USD",
	}).decode(t, &h)

	res := c.do("POST", "/v1/holds/"+h.ID+"/capture", nil)
	if res.status != http.StatusCreated {
		t.Fatalf("capture: %d %s", res.status, res.body)
	}
	var a ledger.Account
	c.do("GET", "/v1/accounts/"+alice.ID, nil).decode(t, &a)
	if a.Posted != 0 {
		t.Fatalf("alice posted = %d, want 0", a.Posted)
	}
}

func TestHoldRelease(t *testing.T) {
	c := newClient(t)
	funding := c.account("Funding", "USD", true)
	alice := c.account("Alice", "USD", false)
	c.transfer(funding.ID, alice.ID, 500)

	var h ledger.Hold
	c.do("POST", "/v1/holds", map[string]any{
		"from": alice.ID, "to": funding.ID, "amount": 400, "currency": "USD",
	}).decode(t, &h)

	wantProblem(t, c.do("POST", "/v1/holds", map[string]any{
		"from": alice.ID, "to": funding.ID, "amount": 101, "currency": "USD",
	}), http.StatusUnprocessableEntity, "insufficient_funds")

	res := c.do("POST", "/v1/holds/"+h.ID+"/release", nil)
	if res.status != http.StatusOK {
		t.Fatalf("release: %d %s", res.status, res.body)
	}
	res.decode(t, &h)
	if h.Status != ledger.HoldReleased {
		t.Fatalf("status = %s", h.Status)
	}
	wantProblem(t, c.do("POST", "/v1/holds/"+h.ID+"/capture", nil), http.StatusConflict, "hold_not_active")
}
