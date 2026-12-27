package ledger

import (
	"context"
	"database/sql"
	"errors"
)

// Response is what an idempotent operation produced, stored verbatim so a
// retry gets byte-for-byte the same answer.
type Response struct {
	Status      int
	ContentType string
	Body        []byte
}

// Idempotent runs fn at most once per key.
//
// The first call with a key runs fn and stores its response in the same
// database transaction as fn's writes, so there is never money moved without
// the key recorded, or a key recorded without the money moved. Later calls
// with the same key and fingerprint return the stored response with
// replayed set. A later call with a different fingerprint (a different
// request reusing the key) fails with CodeIdempotencyKeyReuse.
//
// If fn returns a response with a status of 400 or more, its writes are
// rolled back but the response is still stored: retrying a rejected request
// gets the same rejection. If fn returns an error, nothing is stored and a
// retry runs fn again.
func (l *Ledger) Idempotent(ctx context.Context, key, fingerprint string, fn func(ctx context.Context, tx *Tx) (Response, error)) (resp Response, replayed bool, err error) {
	err = l.Update(ctx, func(ctx context.Context, tx *Tx) error {
		var storedFP string
		err := tx.tx.QueryRowContext(ctx,
			`SELECT fingerprint, status, content_type, body FROM idempotency_keys WHERE key = ?`, key,
		).Scan(&storedFP, &resp.Status, &resp.ContentType, &resp.Body)
		switch {
		case err == nil:
			if storedFP != fingerprint {
				return errorf(CodeIdempotencyKeyReuse,
					"idempotency key %q was already used for a different request", key)
			}
			replayed = true
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}

		if _, err := tx.tx.ExecContext(ctx, `SAVEPOINT idempotent_op`); err != nil {
			return err
		}
		resp, err = fn(ctx, tx)
		if err != nil {
			return err
		}
		if resp.Status >= 400 {
			if _, err := tx.tx.ExecContext(ctx, `ROLLBACK TO idempotent_op`); err != nil {
				return err
			}
		}
		if _, err := tx.tx.ExecContext(ctx, `RELEASE idempotent_op`); err != nil {
			return err
		}
		_, err = tx.tx.ExecContext(ctx,
			`INSERT INTO idempotency_keys (key, fingerprint, status, content_type, body, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			key, fingerprint, resp.Status, resp.ContentType, resp.Body, formatTime(l.now()))
		return err
	})
	if err != nil {
		return Response{}, false, err
	}
	return resp, replayed, nil
}
