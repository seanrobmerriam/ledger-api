package ledger_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/seanrobmerriam/ledger-api/internal/ledger"
)

// fakeClock is a controllable time source for expiry tests.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type holdFixture struct {
	l       *ledger.Ledger
	clock   *fakeClock
	funding ledger.Account
	alice   ledger.Account
	hotel   ledger.Account
}

// newHoldFixture gives Alice 10,000 and a hotel to pay.
func newHoldFixture(t *testing.T) holdFixture {
	t.Helper()
	clock := &fakeClock{now: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)}
	l, err := ledger.Open(context.Background(), ":memory:", ledger.WithClock(clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := l.CheckInvariants(context.Background()); err != nil {
			t.Errorf("invariants broken after test: %v", err)
		}
		l.Close()
	})
	f := holdFixture{l: l, clock: clock}
	f.funding = mustAccount(t, l, "Funding", "USD", true)
	f.alice = mustAccount(t, l, "Alice", "USD", false)
	f.hotel = mustAccount(t, l, "Hotel", "USD", false)
	mustTransfer(t, l, f.funding.ID, f.alice.ID, 10_000, "USD")
	return f
}

func (f holdFixture) hold(t *testing.T, amount int64, expiresIn int64) ledger.Hold {
	t.Helper()
	h, err := f.l.CreateHold(context.Background(), ledger.HoldRequest{
		From: f.alice.ID, To: f.hotel.ID, Amount: amount, Currency: "USD", ExpiresInSeconds: expiresIn,
	})
	if err != nil {
		t.Fatalf("create hold: %v", err)
	}
	return h
}

func TestHoldReservesWithoutMoving(t *testing.T) {
	f := newHoldFixture(t)
	h := f.hold(t, 7_000, 0)

	if h.Status != ledger.HoldActive || h.Amount != 7_000 || h.ExpiresAt != nil {
		t.Fatalf("hold = %+v", h)
	}
	a := balance(t, f.l, f.alice.ID)
	if a.Posted != 10_000 || a.Held != 7_000 || a.Available != 3_000 {
		t.Fatalf("alice = posted %d held %d available %d, want 10000/7000/3000", a.Posted, a.Held, a.Available)
	}

	// Held money cannot be spent twice.
	_, err := f.l.Transfer(context.Background(), ledger.TransferRequest{
		From: f.alice.ID, To: f.hotel.ID, Amount: 3_001, Currency: "USD",
	})
	wantCode(t, err, ledger.CodeInsufficientFunds)
	_, err = f.l.CreateHold(context.Background(), ledger.HoldRequest{
		From: f.alice.ID, To: f.hotel.ID, Amount: 3_001, Currency: "USD",
	})
	wantCode(t, err, ledger.CodeInsufficientFunds)
}

func TestCaptureFullHold(t *testing.T) {
	f := newHoldFixture(t)
	h := f.hold(t, 7_000, 0)

	txn, err := f.l.CaptureHold(context.Background(), h.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if txn.HoldID == nil || *txn.HoldID != h.ID || len(txn.Entries) != 2 {
		t.Fatalf("transaction = %+v", txn)
	}

	got, err := f.l.Hold(context.Background(), h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != ledger.HoldCaptured || got.CapturedAmount != 7_000 || got.TransactionID == nil || *got.TransactionID != txn.ID {
		t.Fatalf("hold after capture = %+v", got)
	}
	a := balance(t, f.l, f.alice.ID)
	if a.Posted != 3_000 || a.Held != 0 || a.Available != 3_000 {
		t.Fatalf("alice = %+v", a)
	}
	if got := balance(t, f.l, f.hotel.ID).Posted; got != 7_000 {
		t.Fatalf("hotel posted = %d, want 7000", got)
	}
}

func TestPartialCaptureReleasesTheRest(t *testing.T) {
	f := newHoldFixture(t)
	h := f.hold(t, 7_000, 0)

	if _, err := f.l.CaptureHold(context.Background(), h.ID, 6_250); err != nil {
		t.Fatal(err)
	}
	a := balance(t, f.l, f.alice.ID)
	if a.Posted != 3_750 || a.Held != 0 || a.Available != 3_750 {
		t.Fatalf("alice = %+v", a)
	}
}

func TestCaptureRejections(t *testing.T) {
	f := newHoldFixture(t)
	ctx := context.Background()
	h := f.hold(t, 1_000, 0)

	_, err := f.l.CaptureHold(ctx, h.ID, 1_001)
	wantCode(t, err, ledger.CodeCaptureExceedsHold)
	_, err = f.l.CaptureHold(ctx, h.ID, -1)
	wantCode(t, err, ledger.CodeInvalid)
	_, err = f.l.CaptureHold(ctx, "hold_missing", 0)
	wantCode(t, err, ledger.CodeNotFound)

	if _, err := f.l.CaptureHold(ctx, h.ID, 0); err != nil {
		t.Fatal(err)
	}
	_, err = f.l.CaptureHold(ctx, h.ID, 0)
	wantCode(t, err, ledger.CodeHoldNotActive)
	_, err = f.l.ReleaseHold(ctx, h.ID)
	wantCode(t, err, ledger.CodeHoldNotActive)
}

func TestReleaseHold(t *testing.T) {
	f := newHoldFixture(t)
	ctx := context.Background()
	h := f.hold(t, 4_000, 0)

	released, err := f.l.ReleaseHold(ctx, h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if released.Status != ledger.HoldReleased {
		t.Fatalf("status = %s, want released", released.Status)
	}
	if a := balance(t, f.l, f.alice.ID); a.Available != 10_000 || a.Held != 0 {
		t.Fatalf("alice = %+v", a)
	}
	_, err = f.l.CaptureHold(ctx, h.ID, 0)
	wantCode(t, err, ledger.CodeHoldNotActive)
}

func TestHoldExpires(t *testing.T) {
	f := newHoldFixture(t)
	ctx := context.Background()
	h := f.hold(t, 4_000, 3600)

	if h.ExpiresAt == nil || !h.ExpiresAt.Equal(f.clock.Now().Add(time.Hour)) {
		t.Fatalf("expires_at = %v", h.ExpiresAt)
	}

	f.clock.Advance(59 * time.Minute)
	if a := balance(t, f.l, f.alice.ID); a.Held != 4_000 {
		t.Fatalf("held before expiry = %d, want 4000", a.Held)
	}

	f.clock.Advance(2 * time.Minute)
	got, err := f.l.Hold(ctx, h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != ledger.HoldExpired {
		t.Fatalf("status = %s, want expired", got.Status)
	}
	if a := balance(t, f.l, f.alice.ID); a.Held != 0 || a.Available != 10_000 {
		t.Fatalf("alice after expiry = %+v", a)
	}
	_, err = f.l.CaptureHold(ctx, h.ID, 0)
	wantCode(t, err, ledger.CodeHoldNotActive)

	// The freed money can be spent in full.
	mustTransfer(t, f.l, f.alice.ID, f.hotel.ID, 10_000, "USD")
}

func TestCreateHoldRejections(t *testing.T) {
	f := newHoldFixture(t)
	euro := mustAccount(t, f.l, "Euro", "EUR", false)
	cases := []struct {
		name string
		req  ledger.HoldRequest
		code ledger.Code
	}{
		{"zero amount", ledger.HoldRequest{From: f.alice.ID, To: f.hotel.ID, Amount: 0, Currency: "USD"}, ledger.CodeInvalid},
		{"negative expiry", ledger.HoldRequest{From: f.alice.ID, To: f.hotel.ID, Amount: 1, Currency: "USD", ExpiresInSeconds: -1}, ledger.CodeInvalid},
		{"same account", ledger.HoldRequest{From: f.alice.ID, To: f.alice.ID, Amount: 1, Currency: "USD"}, ledger.CodeSameAccount},
		{"currency mismatch", ledger.HoldRequest{From: f.alice.ID, To: euro.ID, Amount: 1, Currency: "USD"}, ledger.CodeCurrencyMismatch},
		{"unknown destination", ledger.HoldRequest{From: f.alice.ID, To: "acct_nope", Amount: 1, Currency: "USD"}, ledger.CodeNotFound},
		{"insufficient funds", ledger.HoldRequest{From: f.alice.ID, To: f.hotel.ID, Amount: 10_001, Currency: "USD"}, ledger.CodeInsufficientFunds},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.l.CreateHold(context.Background(), tc.req)
			wantCode(t, err, tc.code)
		})
	}
}
