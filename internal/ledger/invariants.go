package ledger

import (
	"context"
	"errors"
	"fmt"
)

// CheckInvariants scans the whole ledger and reports every rule that does
// not hold. The test suite runs it after every test; an operator could run it
// on a schedule. It returns nil when the books balance.
func (l *Ledger) CheckInvariants(ctx context.Context) error {
	now := formatTime(l.now())
	checks := []struct {
		name  string
		query string
		args  []any
	}{
		{"transaction does not balance or has fewer than two entries",
			`SELECT transaction_id FROM entries GROUP BY transaction_id
			 HAVING SUM(amount) <> 0 OR COUNT(*) < 2`, nil},
		{"transaction has no entries",
			`SELECT t.id FROM transactions t
			 WHERE NOT EXISTS (SELECT 1 FROM entries e WHERE e.transaction_id = t.id)`, nil},
		{"cached balance differs from the sum of entries",
			`SELECT a.id FROM accounts a
			 LEFT JOIN (SELECT account_id, SUM(amount) AS total FROM entries GROUP BY account_id) e
			   ON e.account_id = a.id
			 WHERE a.posted <> COALESCE(e.total, 0)`, nil},
		{"entry currency differs from its account",
			`SELECT e.id FROM entries e
			 JOIN accounts a ON a.id = e.account_id
			 JOIN transactions t ON t.id = e.transaction_id
			 WHERE a.currency <> t.currency`, nil},
		{"account below zero without allow_negative",
			`SELECT id FROM accounts WHERE allow_negative = 0 AND posted < 0`, nil},
		{"active holds exceed the posted balance of an account without allow_negative",
			`SELECT a.id FROM accounts a
			 JOIN holds h ON h.source_account_id = a.id
			 WHERE a.allow_negative = 0 AND h.status = 'active'
			   AND (h.expires_at IS NULL OR h.expires_at > ?)
			 GROUP BY a.id, a.posted
			 HAVING a.posted - SUM(h.amount) < 0`, []any{now}},
		{"captured hold does not match its transaction",
			`SELECT h.id FROM holds h
			 LEFT JOIN transactions t ON t.id = h.transaction_id AND t.hold_id = h.id
			 LEFT JOIN entries e ON e.transaction_id = t.id AND e.account_id = h.destination_account_id
			 WHERE h.status = 'captured' AND (e.amount IS NULL OR e.amount <> h.captured_amount)`, nil},
		{"hold that was not captured has a transaction",
			`SELECT id FROM holds WHERE status <> 'captured' AND transaction_id IS NOT NULL`, nil},
	}

	var errs []error
	for _, c := range checks {
		rows, err := l.db.QueryContext(ctx, c.query, c.args...)
		if err != nil {
			return fmt.Errorf("%s: %w", c.name, err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			errs = append(errs, fmt.Errorf("%s: %s", c.name, id))
		}
		if err := rows.Close(); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}
