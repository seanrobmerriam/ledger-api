package ledger

import (
	"context"
	"strings"
	"testing"
)

// The entries table is append-only at the database level, not just by
// convention in Go code.
func TestEntriesAreAppendOnly(t *testing.T) {
	ctx := context.Background()
	l, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	funding, _ := l.CreateAccount(ctx, NewAccount{Name: "Funding", Currency: "USD", AllowNegative: true})
	alice, _ := l.CreateAccount(ctx, NewAccount{Name: "Alice", Currency: "USD"})
	if _, err := l.Transfer(ctx, TransferRequest{From: funding.ID, To: alice.ID, Amount: 100, Currency: "USD"}); err != nil {
		t.Fatal(err)
	}

	_, err = l.db.ExecContext(ctx, `UPDATE entries SET amount = 1000000`)
	if err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("UPDATE entries: err = %v, want append-only rejection", err)
	}
	_, err = l.db.ExecContext(ctx, `DELETE FROM entries`)
	if err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("DELETE entries: err = %v, want append-only rejection", err)
	}
}

// CheckInvariants must notice a cached balance that disagrees with the
// entries, which is the failure a bug in the posting code would cause.
func TestCheckInvariantsCatchesDrift(t *testing.T) {
	ctx := context.Background()
	l, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	alice, _ := l.CreateAccount(ctx, NewAccount{Name: "Alice", Currency: "USD"})
	if err := l.CheckInvariants(ctx); err != nil {
		t.Fatalf("fresh ledger: %v", err)
	}
	if _, err := l.db.ExecContext(ctx, `UPDATE accounts SET posted = 5 WHERE id = ?`, alice.ID); err != nil {
		t.Fatal(err)
	}
	if err := l.CheckInvariants(ctx); err == nil {
		t.Fatal("CheckInvariants passed with a drifted balance")
	}
}

func TestNewIDIsPrefixedAndSortable(t *testing.T) {
	a := newID("txn")
	b := newID("txn")
	if !strings.HasPrefix(a, "txn_") || len(a) != len("txn_")+26 {
		t.Fatalf("id %q has wrong shape", a)
	}
	if a == b {
		t.Fatal("two ids are equal")
	}
}

func TestCheckInvariantsCatchesBrokenHold(t *testing.T) {
	ctx := context.Background()
	l, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	funding, _ := l.CreateAccount(ctx, NewAccount{Name: "Funding", Currency: "USD", AllowNegative: true})
	alice, _ := l.CreateAccount(ctx, NewAccount{Name: "Alice", Currency: "USD"})
	if _, err := l.Transfer(ctx, TransferRequest{From: funding.ID, To: alice.ID, Amount: 100, Currency: "USD"}); err != nil {
		t.Fatal(err)
	}
	h, err := l.CreateHold(ctx, HoldRequest{From: alice.ID, To: funding.ID, Amount: 80, Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}
	if err := l.CheckInvariants(ctx); err != nil {
		t.Fatalf("valid hold: %v", err)
	}
	// Pretend a bug marked the hold captured without posting a transaction.
	if _, err := l.db.ExecContext(ctx, `UPDATE holds SET status = 'captured', captured_amount = 80 WHERE id = ?`, h.ID); err != nil {
		t.Fatal(err)
	}
	if err := l.CheckInvariants(ctx); err == nil {
		t.Fatal("CheckInvariants passed with a captured hold that has no transaction")
	}
}
