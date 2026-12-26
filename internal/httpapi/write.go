package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/seanrobmerriam/ledger-api/internal/ledger"
)

const (
	maxBodyBytes          = 1 << 20
	maxIdempotencyKeyLen  = 255
	idempotencyKeyHeader  = "Idempotency-Key"
	idempotentReplayedHdr = "Idempotent-Replayed"
)

// writeOp is one write endpoint's logic. It runs inside a ledger transaction
// and returns the success status and value to encode, or an error.
type writeOp func(ctx context.Context, tx *ledger.Tx, r *http.Request, body []byte) (status int, v any, err error)

// write adapts a writeOp into a handler. Without an Idempotency-Key it runs
// the op in a transaction. With one, it hands the op to ledger.Idempotent,
// which stores the encoded response in the same transaction as the op's
// writes and replays it for retries.
func (s *server) write(op writeOp) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
		if err != nil {
			s.writeError(w, r, &ledger.Error{Code: ledger.CodeInvalid, Detail: "request body: " + err.Error()})
			return
		}

		key := r.Header.Get(idempotencyKeyHeader)
		if key == "" {
			var (
				status int
				v      any
			)
			err := s.ledger.Update(r.Context(), func(ctx context.Context, tx *ledger.Tx) error {
				var err error
				status, v, err = op(ctx, tx, r, body)
				return err
			})
			if err != nil {
				s.writeError(w, r, err)
				return
			}
			writeJSON(w, status, v)
			return
		}

		if len(key) > maxIdempotencyKeyLen {
			s.writeError(w, r, &ledger.Error{Code: ledger.CodeInvalid,
				Detail: "Idempotency-Key must be at most 255 characters"})
			return
		}

		resp, replayed, err := s.ledger.Idempotent(r.Context(), key, fingerprint(r, body),
			func(ctx context.Context, tx *ledger.Tx) (ledger.Response, error) {
				status, v, err := op(ctx, tx, r, body)
				var le *ledger.Error
				if errors.As(err, &le) {
					// A business rejection is part of the answer to this
					// request, so it is stored and replayed like a success.
					p := s.problemFor(r, err)
					return encodeResponse(p.Status, "application/problem+json", p)
				}
				if err != nil {
					return ledger.Response{}, err
				}
				return encodeResponse(status, "application/json", v)
			})
		if err != nil {
			s.writeError(w, r, err)
			return
		}
		if replayed {
			w.Header().Set(idempotentReplayedHdr, "true")
		}
		w.Header().Set("Content-Type", resp.ContentType)
		w.WriteHeader(resp.Status)
		_, _ = w.Write(resp.Body)
	}
}

func encodeResponse(status int, contentType string, v any) (ledger.Response, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return ledger.Response{}, err
	}
	return ledger.Response{Status: status, ContentType: contentType, Body: append(b, '\n')}, nil
}

// fingerprint identifies a request for idempotency: same method, path and
// body bytes means the same request.
func fingerprint(r *http.Request, body []byte) string {
	h := sha256.New()
	h.Write([]byte(r.Method))
	h.Write([]byte{0})
	h.Write([]byte(r.URL.Path))
	h.Write([]byte{0})
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}
