package ledger_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/seanrobmerriam/ledger-api/internal/ledger"
)

func newLedger(t *testing.T) *ledger.Ledger {
	t.Helper()
	l, err := ledger.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := l.CheckInvariants(context.Background()); err != nil {
			t.Errorf("invariants broken after test: %v", err)
		}
		l.Close()
	})
	return l
}

func mustAccount(t *testing.T, l *ledger.Ledger, name, currency string, allowNegative bool) ledger.Account {
	t.Helper()
	a, err := l.CreateAccount(context.Background(), ledger.NewAccount{
		Name: name, Currency: currency, AllowNegative: allowNegative,
	})
	if err != nil {
		t.Fatalf("create account %q: %v", name, err)
	}
	return a
}

func mustTransfer(t *testing.T, l *ledger.Ledger, from, to string, amount int64, currency string) ledger.Transaction {
	t.Helper()
	txn, err := l.Transfer(context.Background(), ledger.TransferRequest{
		From: from, To: to, Amount: amount, Currency: currency,
	})
	if err != nil {
		t.Fatalf("transfer %d from %s to %s: %v", amount, from, to, err)
	}
	return txn
}

func balance(t *testing.T, l *ledger.Ledger, id string) ledger.Account {
	t.Helper()
	a, err := l.Account(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func wantCode(t *testing.T, err error, code ledger.Code) {
	t.Helper()
	var le *ledger.Error
	if !errors.As(err, &le) {
		t.Fatalf("err = %v, want a ledger error with code %s", err, code)
	}
	if le.Code != code {
		t.Fatalf("code = %s (%v), want %s", le.Code, err, code)
	}
}

func TestCreateAccount(t *testing.T) {
	l := newLedger(t)
	a := mustAccount(t, l, "Alice", "USD", false)

	if a.ID == "" || a.Currency != "USD" || a.Posted != 0 || a.Available != 0 {
		t.Fatalf("unexpected new account: %+v", a)
	}
	got := balance(t, l, a.ID)
	if got.Name != "Alice" || got.CreatedAt.IsZero() {
		t.Fatalf("read back %+v", got)
	}
}

func TestCreateAccountValidation(t *testing.T) {
	l := newLedger(t)
	cases := map[string]ledger.NewAccount{
		"empty name":         {Name: "", Currency: "USD"},
		"lowercase currency": {Name: "x", Currency: "usd"},
		"short currency":     {Name: "x", Currency: "US"},
		"digits in currency": {Name: "x", Currency: "U5D"},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := l.CreateAccount(context.Background(), req)
			wantCode(t, err, ledger.CodeInvalid)
		})
	}
}

func TestAccountNotFound(t *testing.T) {
	l := newLedger(t)
	_, err := l.Account(context.Background(), "acct_missing")
	wantCode(t, err, ledger.CodeNotFound)
	if !errors.Is(err, ledger.ErrNotFound) {
		t.Fatalf("errors.Is(err, ErrNotFound) = false for %v", err)
	}
}

func TestTransferMovesMoneyAndBalances(t *testing.T) {
	l := newLedger(t)
	funding := mustAccount(t, l, "Funding", "USD", true)
	alice := mustAccount(t, l, "Alice", "USD", false)
	cafe := mustAccount(t, l, "Cafe", "USD", false)

	mustTransfer(t, l, funding.ID, alice.ID, 10_000, "USD")
	txn := mustTransfer(t, l, alice.ID, cafe.ID, 450, "USD")

	if len(txn.Entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(txn.Entries))
	}
	var sum int64
	for _, e := range txn.Entries {
		sum += e.Amount
	}
	if sum != 0 {
		t.Fatalf("entries sum to %d, want 0", sum)
	}

	if got := balance(t, l, alice.ID).Posted; got != 9_550 {
		t.Fatalf("alice posted = %d, want 9550", got)
	}
	if got := balance(t, l, cafe.ID).Available; got != 450 {
		t.Fatalf("cafe available = %d, want 450", got)
	}
	if got := balance(t, l, funding.ID).Posted; got != -10_000 {
		t.Fatalf("funding posted = %d, want -10000", got)
	}

	read, err := l.Transaction(context.Background(), txn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if read.ID != txn.ID || len(read.Entries) != 2 || read.Currency != "USD" {
		t.Fatalf("read back %+v", read)
	}
}

func TestTransferRejections(t *testing.T) {
	l := newLedger(t)
	funding := mustAccount(t, l, "Funding", "USD", true)
	alice := mustAccount(t, l, "Alice", "USD", false)
	bob := mustAccount(t, l, "Bob", "USD", false)
	euro := mustAccount(t, l, "Euro", "EUR", false)
	mustTransfer(t, l, funding.ID, alice.ID, 300, "USD")

	cases := []struct {
		name string
		req  ledger.TransferRequest
		code ledger.Code
	}{
		{"insufficient funds", ledger.TransferRequest{From: alice.ID, To: bob.ID, Amount: 450, Currency: "USD"}, ledger.CodeInsufficientFunds},
		{"zero amount", ledger.TransferRequest{From: alice.ID, To: bob.ID, Amount: 0, Currency: "USD"}, ledger.CodeInvalid},
		{"negative amount", ledger.TransferRequest{From: alice.ID, To: bob.ID, Amount: -5, Currency: "USD"}, ledger.CodeInvalid},
		{"same account", ledger.TransferRequest{From: alice.ID, To: alice.ID, Amount: 5, Currency: "USD"}, ledger.CodeSameAccount},
		{"request currency differs", ledger.TransferRequest{From: alice.ID, To: bob.ID, Amount: 5, Currency: "EUR"}, ledger.CodeCurrencyMismatch},
		{"account currencies differ", ledger.TransferRequest{From: alice.ID, To: euro.ID, Amount: 5, Currency: "USD"}, ledger.CodeCurrencyMismatch},
		{"unknown source", ledger.TransferRequest{From: "acct_nope", To: bob.ID, Amount: 5, Currency: "USD"}, ledger.CodeNotFound},
		{"unknown destination", ledger.TransferRequest{From: alice.ID, To: "acct_nope", Amount: 5, Currency: "USD"}, ledger.CodeNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := l.Transfer(context.Background(), tc.req)
			wantCode(t, err, tc.code)
		})
	}

	// None of the rejected transfers may have moved anything.
	if got := balance(t, l, alice.ID).Posted; got != 300 {
		t.Fatalf("alice posted = %d after rejections, want 300", got)
	}
	if got := balance(t, l, bob.ID).Posted; got != 0 {
		t.Fatalf("bob posted = %d after rejections, want 0", got)
	}
}

func TestTransferRejectsOverflow(t *testing.T) {
	l := newLedger(t)
	funding := mustAccount(t, l, "Funding", "USD", true)
	whale := mustAccount(t, l, "Whale", "USD", false)
	const maxInt64 = 1<<63 - 1
	mustTransfer(t, l, funding.ID, whale.ID, maxInt64, "USD")

	other := mustAccount(t, l, "Other funding", "USD", true)
	_, err := l.Transfer(context.Background(), ledger.TransferRequest{From: other.ID, To: whale.ID, Amount: 1, Currency: "USD"})
	wantCode(t, err, ledger.CodeInvalid)
}

func TestEntriesPagination(t *testing.T) {
	l := newLedger(t)
	funding := mustAccount(t, l, "Funding", "USD", true)
	alice := mustAccount(t, l, "Alice", "USD", false)
	for i := int64(1); i <= 5; i++ {
		mustTransfer(t, l, funding.ID, alice.ID, i, "USD")
	}

	ctx := context.Background()
	page1, next, err := l.Entries(ctx, alice.ID, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page1) != 2 || page1[0].Amount != 5 || page1[1].Amount != 4 || next == "" {
		t.Fatalf("page1 = %+v next=%q", page1, next)
	}
	page2, next, err := l.Entries(ctx, alice.ID, 2, next)
	if err != nil {
		t.Fatal(err)
	}
	if len(page2) != 2 || page2[0].Amount != 3 || page2[1].Amount != 2 {
		t.Fatalf("page2 = %+v", page2)
	}
	page3, next, err := l.Entries(ctx, alice.ID, 2, next)
	if err != nil {
		t.Fatal(err)
	}
	if len(page3) != 1 || page3[0].Amount != 1 || next != "" {
		t.Fatalf("page3 = %+v next=%q", page3, next)
	}

	_, _, err = l.Entries(ctx, "acct_nope", 2, "")
	wantCode(t, err, ledger.CodeNotFound)
	_, _, err = l.Entries(ctx, alice.ID, 2, "ent_bogus")
	wantCode(t, err, ledger.CodeInvalid)
}

// TestConcurrentTransfersNeverOverdraw hammers a small set of accounts from
// many goroutines. Whatever order the transfers land in, no customer account
// may go negative and every transaction must still balance.
func TestConcurrentTransfersNeverOverdraw(t *testing.T) {
	l := newLedger(t)
	funding := mustAccount(t, l, "Funding", "USD", true)
	accounts := make([]ledger.Account, 4)
	for i := range accounts {
		accounts[i] = mustAccount(t, l, "Customer", "USD", false)
		mustTransfer(t, l, funding.ID, accounts[i].ID, 1_000, "USD")
	}

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				from := accounts[(g+i)%len(accounts)]
				to := accounts[(g+i+1)%len(accounts)]
				_, err := l.Transfer(context.Background(), ledger.TransferRequest{
					From: from.ID, To: to.ID, Amount: int64(37 + g), Currency: "USD",
				})
				var le *ledger.Error
				if err != nil && !(errors.As(err, &le) && le.Code == ledger.CodeInsufficientFunds) {
					t.Errorf("unexpected error: %v", err)
					return
				}
			}
		}(g)
	}
	wg.Wait()

	var total int64
	for _, a := range accounts {
		got := balance(t, l, a.ID)
		if got.Posted < 0 {
			t.Fatalf("account %s overdrawn: %d", a.ID, got.Posted)
		}
		total += got.Posted
	}
	if total != 4_000 {
		t.Fatalf("customer total = %d, want 4000", total)
	}
}
