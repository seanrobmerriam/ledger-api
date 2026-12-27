package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"
)

// Transaction is a balanced set of entries: they always sum to zero.
type Transaction struct {
	ID          string    `json:"id"`
	Description string    `json:"description"`
	Currency    string    `json:"currency"`
	Entries     []Entry   `json:"entries"`
	HoldID      *string   `json:"hold_id"`
	CreatedAt   time.Time `json:"created_at"`
}

// Entry moves a signed amount on one account. Negative is money out of the
// account, positive is money in.
type Entry struct {
	ID            string    `json:"id"`
	TransactionID string    `json:"transaction_id"`
	AccountID     string    `json:"account_id"`
	Amount        int64     `json:"amount"`
	CreatedAt     time.Time `json:"created_at"`
}

// TransferRequest moves Amount from one account to another.
type TransferRequest struct {
	From        string `json:"from"`
	To          string `json:"to"`
	Amount      int64  `json:"amount"`
	Currency    string `json:"currency"`
	Description string `json:"description"`
}

const maxDescriptionLen = 500

// Transfer moves money between two accounts.
func (l *Ledger) Transfer(ctx context.Context, req TransferRequest) (Transaction, error) {
	var txn Transaction
	err := l.Update(ctx, func(ctx context.Context, tx *Tx) error {
		var err error
		txn, err = tx.Transfer(ctx, req)
		return err
	})
	return txn, err
}

// Transfer moves money between two accounts inside tx.
func (tx *Tx) Transfer(ctx context.Context, req TransferRequest) (Transaction, error) {
	if err := validateMovement(req.From, req.To, req.Amount, req.Currency, req.Description); err != nil {
		return Transaction{}, err
	}
	return tx.post(ctx, req.Description, req.Currency, nil, []leg{
		{accountID: req.From, amount: -req.Amount},
		{accountID: req.To, amount: req.Amount},
	})
}

func validateMovement(from, to string, amount int64, currency, description string) error {
	switch {
	case amount <= 0:
		return errorf(CodeInvalid, "amount must be a positive integer of minor units, got %d", amount)
	case !validCurrency(currency):
		return errorf(CodeInvalid, "currency %q is not a three-letter ISO 4217 code", currency)
	case len(description) > maxDescriptionLen:
		return errorf(CodeInvalid, "description is longer than %d characters", maxDescriptionLen)
	case from == "" || to == "":
		return errorf(CodeInvalid, "from and to are required")
	case from == to:
		return errorf(CodeSameAccount, "cannot move money from account %s to itself", from)
	}
	return nil
}

type leg struct {
	accountID string
	amount    int64
}

// post is the only code path that writes entries. It checks every rule a
// posting must satisfy before writing anything:
//
//   - the legs sum to zero (double entry);
//   - every account exists and is in the transaction's currency;
//   - no account without allow_negative ends below its held amount;
//   - no balance overflows int64.
func (tx *Tx) post(ctx context.Context, description, currency string, holdID *string, legs []leg) (Transaction, error) {
	if len(legs) < 2 {
		return Transaction{}, fmt.Errorf("post: need at least two legs, got %d", len(legs))
	}
	var sum int64
	for _, lg := range legs {
		sum += lg.amount
	}
	if sum != 0 {
		return Transaction{}, fmt.Errorf("post: legs sum to %d, not zero", sum)
	}

	for _, lg := range legs {
		a, err := tx.Account(ctx, lg.accountID)
		if err != nil {
			return Transaction{}, err
		}
		if a.Currency != currency {
			return Transaction{}, errorf(CodeCurrencyMismatch,
				"account %s holds %s, transaction is in %s", a.ID, a.Currency, currency)
		}
		if lg.amount > 0 && a.Posted > math.MaxInt64-lg.amount {
			return Transaction{}, errorf(CodeInvalid, "crediting %d would overflow account %s", lg.amount, a.ID)
		}
		if lg.amount < 0 && a.Posted < math.MinInt64-lg.amount {
			return Transaction{}, errorf(CodeInvalid, "debiting %d would overflow account %s", -lg.amount, a.ID)
		}
		if lg.amount < 0 && !a.AllowNegative && a.Available+lg.amount < 0 {
			return Transaction{}, errorf(CodeInsufficientFunds,
				"account %s has %d available, needs %d", a.ID, a.Available, -lg.amount)
		}
	}

	now := tx.l.now()
	txn := Transaction{
		ID:          newID("txn"),
		Description: description,
		Currency:    currency,
		HoldID:      holdID,
		CreatedAt:   now,
	}
	if _, err := tx.tx.ExecContext(ctx,
		`INSERT INTO transactions (id, description, currency, hold_id, created_at) VALUES (?, ?, ?, ?, ?)`,
		txn.ID, txn.Description, txn.Currency, holdID, formatTime(now)); err != nil {
		return Transaction{}, err
	}
	for _, lg := range legs {
		e := Entry{ID: newID("ent"), TransactionID: txn.ID, AccountID: lg.accountID, Amount: lg.amount, CreatedAt: now}
		if _, err := tx.tx.ExecContext(ctx,
			`INSERT INTO entries (id, transaction_id, account_id, amount, created_at) VALUES (?, ?, ?, ?, ?)`,
			e.ID, e.TransactionID, e.AccountID, e.Amount, formatTime(now)); err != nil {
			return Transaction{}, err
		}
		if _, err := tx.tx.ExecContext(ctx,
			`UPDATE accounts SET posted = posted + ? WHERE id = ?`, lg.amount, lg.accountID); err != nil {
			return Transaction{}, err
		}
		txn.Entries = append(txn.Entries, e)
	}
	return txn, nil
}

// Transaction reads a transaction and its entries.
func (l *Ledger) Transaction(ctx context.Context, id string) (Transaction, error) {
	return getTransaction(ctx, l.db, id)
}

func getTransaction(ctx context.Context, q querier, id string) (Transaction, error) {
	var (
		txn     Transaction
		created string
	)
	err := q.QueryRowContext(ctx,
		`SELECT id, description, currency, hold_id, created_at FROM transactions WHERE id = ?`, id,
	).Scan(&txn.ID, &txn.Description, &txn.Currency, &txn.HoldID, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return Transaction{}, errorf(CodeNotFound, "transaction %s does not exist", id)
	}
	if err != nil {
		return Transaction{}, err
	}
	if txn.CreatedAt, err = parseTime(created); err != nil {
		return Transaction{}, err
	}
	txn.Entries, err = scanEntries(q.QueryContext(ctx,
		`SELECT id, transaction_id, account_id, amount, created_at FROM entries WHERE transaction_id = ? ORDER BY seq`, id))
	if err != nil {
		return Transaction{}, err
	}
	return txn, nil
}

// Entries lists an account's entries, newest first. after is the id of the
// last entry on the previous page; next is empty on the last page.
func (l *Ledger) Entries(ctx context.Context, accountID string, limit int, after string) (entries []Entry, next string, err error) {
	if limit < 1 || limit > 100 {
		return nil, "", errorf(CodeInvalid, "limit must be between 1 and 100, got %d", limit)
	}
	if _, err := getAccount(ctx, l.db, accountID, l.now()); err != nil {
		return nil, "", err
	}

	cursor := int64(math.MaxInt64)
	if after != "" {
		err := l.db.QueryRowContext(ctx,
			`SELECT seq FROM entries WHERE id = ? AND account_id = ?`, after, accountID).Scan(&cursor)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", errorf(CodeInvalid, "after %q is not an entry on account %s", after, accountID)
		}
		if err != nil {
			return nil, "", err
		}
	}

	// Fetch one extra row to learn whether another page exists.
	entries, err = scanEntries(l.db.QueryContext(ctx,
		`SELECT id, transaction_id, account_id, amount, created_at FROM entries
		 WHERE account_id = ? AND seq < ? ORDER BY seq DESC LIMIT ?`, accountID, cursor, limit+1))
	if err != nil {
		return nil, "", err
	}
	if len(entries) > limit {
		entries = entries[:limit]
		next = entries[limit-1].ID
	}
	return entries, next, nil
}

func scanEntries(rows *sql.Rows, err error) ([]Entry, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []Entry{}
	for rows.Next() {
		var (
			e       Entry
			created string
		)
		if err := rows.Scan(&e.ID, &e.TransactionID, &e.AccountID, &e.Amount, &created); err != nil {
			return nil, err
		}
		if e.CreatedAt, err = parseTime(created); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, rows.Err()
}
