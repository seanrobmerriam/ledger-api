package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/seanrobmerriam/ledger-api/internal/ledger"
)

// decodeJSON parses exactly one JSON object from body into v. Unknown
// fields, trailing data, fractional amounts and amounts sent as strings are
// all rejected: for money, a strict parser is cheaper than a surprising one.
// With allowEmpty, an empty body leaves v untouched.
func decodeJSON(body []byte, v any, allowEmpty bool) error {
	if allowEmpty && len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return &ledger.Error{Code: ledger.CodeInvalid, Detail: "request body: " + err.Error()}
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return &ledger.Error{Code: ledger.CodeInvalid, Detail: "request body must be a single JSON object"}
	}
	return nil
}

var statusByCode = map[ledger.Code]int{
	ledger.CodeInvalid:             http.StatusBadRequest,
	ledger.CodeNotFound:            http.StatusNotFound,
	ledger.CodeInsufficientFunds:   http.StatusUnprocessableEntity,
	ledger.CodeCurrencyMismatch:    http.StatusUnprocessableEntity,
	ledger.CodeSameAccount:         http.StatusUnprocessableEntity,
	ledger.CodeHoldNotActive:       http.StatusConflict,
	ledger.CodeCaptureExceedsHold:  http.StatusUnprocessableEntity,
	ledger.CodeIdempotencyKeyReuse: http.StatusUnprocessableEntity,
}

var titleByCode = map[ledger.Code]string{
	ledger.CodeInvalid:             "Invalid request",
	ledger.CodeNotFound:            "Not found",
	ledger.CodeInsufficientFunds:   "Insufficient funds",
	ledger.CodeCurrencyMismatch:    "Currency mismatch",
	ledger.CodeSameAccount:         "Same account",
	ledger.CodeHoldNotActive:       "Hold not active",
	ledger.CodeCaptureExceedsHold:  "Capture exceeds hold",
	ledger.CodeIdempotencyKeyReuse: "Idempotency key reused",
}

// problemFor turns an error into a problem body. Business errors keep their
// detail; anything else is logged and hidden behind a generic 500.
func (s *server) problemFor(r *http.Request, err error) problem {
	var le *ledger.Error
	if errors.As(err, &le) {
		status, ok := statusByCode[le.Code]
		if !ok {
			status = http.StatusUnprocessableEntity
		}
		title := titleByCode[le.Code]
		if title == "" {
			title = string(le.Code)
		}
		return newProblem(status, string(le.Code), title, le.Detail)
	}
	s.log.ErrorContext(r.Context(), "internal error", "method", r.Method, "path", r.URL.Path, "err", err)
	return newProblem(http.StatusInternalServerError, "internal", "Internal error", "")
}

func (s *server) writeError(w http.ResponseWriter, r *http.Request, err error) {
	writeProblem(w, s.problemFor(r, err))
}

// Read endpoints.

func (s *server) handleGetAccount(w http.ResponseWriter, r *http.Request) {
	a, err := s.ledger.Account(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, a)
}

type entriesPage struct {
	Data []ledger.Entry `json:"data"`
	Next string         `json:"next"`
}

func (s *server) handleListEntries(w http.ResponseWriter, r *http.Request) {
	limit := 25
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			s.writeError(w, r, &ledger.Error{Code: ledger.CodeInvalid, Detail: "limit must be an integer"})
			return
		}
		limit = n
	}
	entries, next, err := s.ledger.Entries(r.Context(), r.PathValue("id"), limit, r.URL.Query().Get("after"))
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, entriesPage{Data: entries, Next: next})
}

func (s *server) handleGetTransaction(w http.ResponseWriter, r *http.Request) {
	txn, err := s.ledger.Transaction(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, txn)
}

func (s *server) handleGetHold(w http.ResponseWriter, r *http.Request) {
	h, err := s.ledger.Hold(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, h)
}

// Write operations. Each runs inside a ledger transaction supplied by
// s.write, which also handles Idempotency-Key.

func opCreateAccount(ctx context.Context, tx *ledger.Tx, r *http.Request, body []byte) (int, any, error) {
	var req ledger.NewAccount
	if err := decodeJSON(body, &req, false); err != nil {
		return 0, nil, err
	}
	a, err := tx.CreateAccount(ctx, req)
	return http.StatusCreated, a, err
}

func opTransfer(ctx context.Context, tx *ledger.Tx, r *http.Request, body []byte) (int, any, error) {
	var req ledger.TransferRequest
	if err := decodeJSON(body, &req, false); err != nil {
		return 0, nil, err
	}
	txn, err := tx.Transfer(ctx, req)
	return http.StatusCreated, txn, err
}

func opCreateHold(ctx context.Context, tx *ledger.Tx, r *http.Request, body []byte) (int, any, error) {
	var req ledger.HoldRequest
	if err := decodeJSON(body, &req, false); err != nil {
		return 0, nil, err
	}
	h, err := tx.CreateHold(ctx, req)
	return http.StatusCreated, h, err
}

type captureRequest struct {
	Amount int64 `json:"amount"`
}

func opCaptureHold(ctx context.Context, tx *ledger.Tx, r *http.Request, body []byte) (int, any, error) {
	var req captureRequest
	if err := decodeJSON(body, &req, true); err != nil {
		return 0, nil, err
	}
	txn, err := tx.CaptureHold(ctx, r.PathValue("id"), req.Amount)
	return http.StatusCreated, txn, err
}

func opReleaseHold(ctx context.Context, tx *ledger.Tx, r *http.Request, body []byte) (int, any, error) {
	if err := decodeJSON(body, &struct{}{}, true); err != nil {
		return 0, nil, err
	}
	h, err := tx.ReleaseHold(ctx, r.PathValue("id"))
	return http.StatusOK, h, err
}
