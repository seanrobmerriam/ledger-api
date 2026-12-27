package ledger_test

import (
	"context"
	"errors"
	"testing"

	"github.com/seanrobmerriam/ledger-api/internal/ledger"
)

func TestIdempotentReplaysStoredResponse(t *testing.T) {
	l := newLedger(t)
	funding := mustAccount(t, l, "Funding", "USD", true)
	alice := mustAccount(t, l, "Alice", "USD", false)
	ctx := context.Background()

	calls := 0
	op := func(ctx context.Context, tx *ledger.Tx) (ledger.Response, error) {
		calls++
		txn, err := tx.Transfer(ctx, ledger.TransferRequest{From: funding.ID, To: alice.ID, Amount: 100, Currency: "USD"})
		if err != nil {
			return ledger.Response{}, err
		}
		return ledger.Response{Status: 201, ContentType: "application/json", Body: []byte(txn.ID)}, nil
	}

	first, replayed, err := l.Idempotent(ctx, "key-1", "fp-a", op)
	if err != nil || replayed || first.Status != 201 {
		t.Fatalf("first call: resp %+v replayed %v err %v", first, replayed, err)
	}
	second, replayed, err := l.Idempotent(ctx, "key-1", "fp-a", op)
	if err != nil || !replayed {
		t.Fatalf("second call: replayed %v err %v", replayed, err)
	}
	if string(second.Body) != string(first.Body) || second.Status != 201 || second.ContentType != "application/json" {
		t.Fatalf("replay %+v differs from original %+v", second, first)
	}
	if calls != 1 {
		t.Fatalf("operation ran %d times, want 1", calls)
	}
	if got := balance(t, l, alice.ID).Posted; got != 100 {
		t.Fatalf("alice posted = %d, want 100 (money moved once)", got)
	}
}

func TestIdempotentRejectsKeyReuse(t *testing.T) {
	l := newLedger(t)
	ctx := context.Background()
	ok := func(ctx context.Context, tx *ledger.Tx) (ledger.Response, error) {
		return ledger.Response{Status: 200, ContentType: "application/json", Body: []byte("{}")}, nil
	}
	if _, _, err := l.Idempotent(ctx, "key-1", "fp-a", ok); err != nil {
		t.Fatal(err)
	}
	_, _, err := l.Idempotent(ctx, "key-1", "fp-b", ok)
	wantCode(t, err, ledger.CodeIdempotencyKeyReuse)
}

// A business failure is stored like a success, but anything the operation
// wrote before failing is rolled back.
func TestIdempotentStoresFailureAndRollsBackWrites(t *testing.T) {
	l := newLedger(t)
	ctx := context.Background()

	var ghostID string
	_, _, err := l.Idempotent(ctx, "key-1", "fp", func(ctx context.Context, tx *ledger.Tx) (ledger.Response, error) {
		ghost, err := tx.CreateAccount(ctx, ledger.NewAccount{Name: "Ghost", Currency: "USD"})
		if err != nil {
			return ledger.Response{}, err
		}
		ghostID = ghost.ID
		return ledger.Response{Status: 422, ContentType: "application/problem+json", Body: []byte(`{"code":"x"}`)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = l.Account(ctx, ghostID)
	wantCode(t, err, ledger.CodeNotFound) // writes before a 4xx must roll back

	resp, replayed, err := l.Idempotent(ctx, "key-1", "fp", func(ctx context.Context, tx *ledger.Tx) (ledger.Response, error) {
		t.Fatal("operation must not run again")
		return ledger.Response{}, nil
	})
	if err != nil || !replayed || resp.Status != 422 {
		t.Fatalf("replay: %+v replayed %v err %v", resp, replayed, err)
	}
}

// An internal error stores nothing, so the client's retry runs again.
func TestIdempotentDoesNotStoreInternalErrors(t *testing.T) {
	l := newLedger(t)
	ctx := context.Background()
	boom := errors.New("disk on fire")

	_, _, err := l.Idempotent(ctx, "key-1", "fp", func(ctx context.Context, tx *ledger.Tx) (ledger.Response, error) {
		return ledger.Response{}, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}

	ran := false
	_, replayed, err := l.Idempotent(ctx, "key-1", "fp", func(ctx context.Context, tx *ledger.Tx) (ledger.Response, error) {
		ran = true
		return ledger.Response{Status: 200, ContentType: "application/json", Body: []byte("{}")}, nil
	})
	if err != nil || replayed || !ran {
		t.Fatalf("retry: ran %v replayed %v err %v", ran, replayed, err)
	}
}
