package ledger

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Account is a balance in one currency.
type Account struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Currency      string    `json:"currency"`
	AllowNegative bool      `json:"allow_negative"`
	Posted        int64     `json:"posted"`
	Held          int64     `json:"held"`
	Available     int64     `json:"available"`
	CreatedAt     time.Time `json:"created_at"`
}

// NewAccount is the input to CreateAccount.
type NewAccount struct {
	Name          string `json:"name"`
	Currency      string `json:"currency"`
	AllowNegative bool   `json:"allow_negative"`
}

const maxNameLen = 200

func validCurrency(c string) bool {
	if len(c) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		if c[i] < 'A' || c[i] > 'Z' {
			return false
		}
	}
	return true
}

// CreateAccount opens an account with a zero balance.
func (l *Ledger) CreateAccount(ctx context.Context, req NewAccount) (Account, error) {
	var a Account
	err := l.Update(ctx, func(ctx context.Context, tx *Tx) error {
		var err error
		a, err = tx.CreateAccount(ctx, req)
		return err
	})
	return a, err
}

// CreateAccount opens an account inside tx.
func (tx *Tx) CreateAccount(ctx context.Context, req NewAccount) (Account, error) {
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > maxNameLen {
		return Account{}, errorf(CodeInvalid, "name must be 1 to %d characters", maxNameLen)
	}
	if !validCurrency(req.Currency) {
		return Account{}, errorf(CodeInvalid, "currency %q is not a three-letter ISO 4217 code", req.Currency)
	}

	a := Account{
		ID:            newID("acct"),
		Name:          req.Name,
		Currency:      req.Currency,
		AllowNegative: req.AllowNegative,
		CreatedAt:     tx.l.now(),
	}
	_, err := tx.tx.ExecContext(ctx,
		`INSERT INTO accounts (id, name, currency, allow_negative, created_at) VALUES (?, ?, ?, ?, ?)`,
		a.ID, a.Name, a.Currency, a.AllowNegative, formatTime(a.CreatedAt))
	if err != nil {
		return Account{}, err
	}
	return a, nil
}

// Account reads an account and its balances.
func (l *Ledger) Account(ctx context.Context, id string) (Account, error) {
	return getAccount(ctx, l.db, id, l.now())
}

// Account reads an account inside tx.
func (tx *Tx) Account(ctx context.Context, id string) (Account, error) {
	return getAccount(ctx, tx.tx, id, tx.l.now())
}

func getAccount(ctx context.Context, q querier, id string, now time.Time) (Account, error) {
	var (
		a       Account
		created string
	)
	err := q.QueryRowContext(ctx,
		`SELECT id, name, currency, allow_negative, posted, created_at FROM accounts WHERE id = ?`, id,
	).Scan(&a.ID, &a.Name, &a.Currency, &a.AllowNegative, &a.Posted, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, errorf(CodeNotFound, "account %s does not exist", id)
	}
	if err != nil {
		return Account{}, err
	}
	if a.CreatedAt, err = parseTime(created); err != nil {
		return Account{}, err
	}
	if a.Held, err = heldAmount(ctx, q, id, now); err != nil {
		return Account{}, err
	}
	a.Available = a.Posted - a.Held
	return a, nil
}

// heldAmount is the total reserved on an account by holds that are active
// and not yet expired at now.
func heldAmount(ctx context.Context, q querier, accountID string, now time.Time) (int64, error) {
	var held int64
	err := q.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(amount), 0) FROM holds
		 WHERE source_account_id = ? AND status = 'active'
		   AND (expires_at IS NULL OR expires_at > ?)`,
		accountID, formatTime(now)).Scan(&held)
	return held, err
}
