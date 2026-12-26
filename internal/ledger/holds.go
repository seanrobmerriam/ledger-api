package ledger

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// HoldStatus is where a hold is in its life.
type HoldStatus string

const (
	HoldActive   HoldStatus = "active"
	HoldCaptured HoldStatus = "captured"
	HoldReleased HoldStatus = "released"
	HoldExpired  HoldStatus = "expired"
)

// Hold reserves money on the source account for a later capture. Until it
// is captured, released or expires, it lowers the source's available balance
// without moving any money.
type Hold struct {
	ID                   string     `json:"id"`
	SourceAccountID      string     `json:"source_account_id"`
	DestinationAccountID string     `json:"destination_account_id"`
	Currency             string     `json:"currency"`
	Amount               int64      `json:"amount"`
	Status               HoldStatus `json:"status"`
	CapturedAmount       int64      `json:"captured_amount"`
	ExpiresAt            *time.Time `json:"expires_at"`
	TransactionID        *string    `json:"transaction_id"`
	CreatedAt            time.Time  `json:"created_at"`
}

// HoldRequest is the input to CreateHold. ExpiresInSeconds of zero means the
// hold never expires.
type HoldRequest struct {
	From             string `json:"from"`
	To               string `json:"to"`
	Amount           int64  `json:"amount"`
	Currency         string `json:"currency"`
	ExpiresInSeconds int64  `json:"expires_in_seconds"`
}

const maxHoldSeconds = 90 * 24 * 60 * 60

// CreateHold reserves funds on an account.
func (l *Ledger) CreateHold(ctx context.Context, req HoldRequest) (Hold, error) {
	var h Hold
	err := l.Update(ctx, func(ctx context.Context, tx *Tx) error {
		var err error
		h, err = tx.CreateHold(ctx, req)
		return err
	})
	return h, err
}

// CreateHold reserves funds inside tx.
func (tx *Tx) CreateHold(ctx context.Context, req HoldRequest) (Hold, error) {
	if err := validateMovement(req.From, req.To, req.Amount, req.Currency, ""); err != nil {
		return Hold{}, err
	}
	if req.ExpiresInSeconds < 0 || req.ExpiresInSeconds > maxHoldSeconds {
		return Hold{}, errorf(CodeInvalid, "expires_in_seconds must be between 0 and %d", maxHoldSeconds)
	}

	src, err := tx.Account(ctx, req.From)
	if err != nil {
		return Hold{}, err
	}
	dst, err := tx.Account(ctx, req.To)
	if err != nil {
		return Hold{}, err
	}
	for _, a := range []Account{src, dst} {
		if a.Currency != req.Currency {
			return Hold{}, errorf(CodeCurrencyMismatch, "account %s holds %s, hold is in %s", a.ID, a.Currency, req.Currency)
		}
	}
	if !src.AllowNegative && src.Available < req.Amount {
		return Hold{}, errorf(CodeInsufficientFunds,
			"account %s has %d available, hold needs %d", src.ID, src.Available, req.Amount)
	}

	now := tx.l.now()
	h := Hold{
		ID:                   newID("hold"),
		SourceAccountID:      src.ID,
		DestinationAccountID: dst.ID,
		Currency:             req.Currency,
		Amount:               req.Amount,
		Status:               HoldActive,
		CreatedAt:            now,
	}
	var expires *string
	if req.ExpiresInSeconds > 0 {
		at := now.Add(time.Duration(req.ExpiresInSeconds) * time.Second)
		h.ExpiresAt = &at
		s := formatTime(at)
		expires = &s
	}
	_, err = tx.tx.ExecContext(ctx,
		`INSERT INTO holds (id, source_account_id, destination_account_id, currency, amount, status, expires_at, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, 'active', ?, ?, ?)`,
		h.ID, h.SourceAccountID, h.DestinationAccountID, h.Currency, h.Amount, expires, formatTime(now), formatTime(now))
	if err != nil {
		return Hold{}, err
	}
	return h, nil
}

// Hold reads a hold.
func (l *Ledger) Hold(ctx context.Context, id string) (Hold, error) {
	return getHold(ctx, l.db, id, l.now())
}

// CaptureHold turns a hold into a transfer. An amount of zero captures the
// whole hold; a smaller amount captures part of it and releases the rest.
func (l *Ledger) CaptureHold(ctx context.Context, id string, amount int64) (Transaction, error) {
	var txn Transaction
	err := l.Update(ctx, func(ctx context.Context, tx *Tx) error {
		var err error
		txn, err = tx.CaptureHold(ctx, id, amount)
		return err
	})
	return txn, err
}

// CaptureHold captures a hold inside tx.
func (tx *Tx) CaptureHold(ctx context.Context, id string, amount int64) (Transaction, error) {
	if amount < 0 {
		return Transaction{}, errorf(CodeInvalid, "capture amount must be positive, got %d", amount)
	}
	h, err := tx.activeHold(ctx, id)
	if err != nil {
		return Transaction{}, err
	}
	if amount == 0 {
		amount = h.Amount
	}
	if amount > h.Amount {
		return Transaction{}, errorf(CodeCaptureExceedsHold,
			"capture of %d is more than hold %s of %d", amount, h.ID, h.Amount)
	}

	// Close the hold first, so the posting below sees the reserved money as
	// available again. Both writes commit or roll back together.
	if err := tx.setHoldStatus(ctx, h.ID, HoldCaptured, amount); err != nil {
		return Transaction{}, err
	}
	txn, err := tx.post(ctx, "capture of "+h.ID, h.Currency, &h.ID, []leg{
		{accountID: h.SourceAccountID, amount: -amount},
		{accountID: h.DestinationAccountID, amount: amount},
	})
	if err != nil {
		return Transaction{}, err
	}
	if _, err := tx.tx.ExecContext(ctx, `UPDATE holds SET transaction_id = ? WHERE id = ?`, txn.ID, h.ID); err != nil {
		return Transaction{}, err
	}
	return txn, nil
}

// ReleaseHold cancels an active hold and frees the reserved money.
func (l *Ledger) ReleaseHold(ctx context.Context, id string) (Hold, error) {
	var h Hold
	err := l.Update(ctx, func(ctx context.Context, tx *Tx) error {
		var err error
		h, err = tx.ReleaseHold(ctx, id)
		return err
	})
	return h, err
}

// ReleaseHold releases a hold inside tx.
func (tx *Tx) ReleaseHold(ctx context.Context, id string) (Hold, error) {
	h, err := tx.activeHold(ctx, id)
	if err != nil {
		return Hold{}, err
	}
	if err := tx.setHoldStatus(ctx, h.ID, HoldReleased, 0); err != nil {
		return Hold{}, err
	}
	h.Status = HoldReleased
	return h, nil
}

func (tx *Tx) activeHold(ctx context.Context, id string) (Hold, error) {
	h, err := getHold(ctx, tx.tx, id, tx.l.now())
	if err != nil {
		return Hold{}, err
	}
	if h.Status != HoldActive {
		return Hold{}, errorf(CodeHoldNotActive, "hold %s is %s", h.ID, h.Status)
	}
	return h, nil
}

func (tx *Tx) setHoldStatus(ctx context.Context, id string, status HoldStatus, captured int64) error {
	res, err := tx.tx.ExecContext(ctx,
		`UPDATE holds SET status = ?, captured_amount = ?, updated_at = ? WHERE id = ? AND status = 'active'`,
		status, captured, formatTime(tx.l.now()), id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errorf(CodeHoldNotActive, "hold %s is no longer active", id)
	}
	return nil
}

func getHold(ctx context.Context, q querier, id string, now time.Time) (Hold, error) {
	var (
		h       Hold
		status  string
		expires sql.NullString
		created string
	)
	err := q.QueryRowContext(ctx,
		`SELECT id, source_account_id, destination_account_id, currency, amount, status,
		        captured_amount, expires_at, transaction_id, created_at
		 FROM holds WHERE id = ?`, id,
	).Scan(&h.ID, &h.SourceAccountID, &h.DestinationAccountID, &h.Currency, &h.Amount, &status,
		&h.CapturedAmount, &expires, &h.TransactionID, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return Hold{}, errorf(CodeNotFound, "hold %s does not exist", id)
	}
	if err != nil {
		return Hold{}, err
	}
	if h.CreatedAt, err = parseTime(created); err != nil {
		return Hold{}, err
	}
	h.Status = HoldStatus(status)
	if expires.Valid {
		at, err := parseTime(expires.String)
		if err != nil {
			return Hold{}, err
		}
		h.ExpiresAt = &at
		if h.Status == HoldActive && !now.Before(at) {
			h.Status = HoldExpired
		}
	}
	return h, nil
}
