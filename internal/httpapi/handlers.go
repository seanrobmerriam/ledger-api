package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/seanrobmerriam/ledger-api/internal/ledger"
)

const maxBodyBytes = 1 << 20

// decodeBody reads exactly one JSON object into v. Unknown fields, trailing
// data, fractional amounts and amounts sent as strings are all rejected:
// for money, a strict parser is cheaper than a surprising one.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) error {
	return decode(w, r, v, false)
}

// decodeOptionalBody is decodeBody for endpoints where every field is
// optional, so an empty body is fine.
func decodeOptionalBody(w http.ResponseWriter, r *http.Request, v any) error {
	return decode(w, r, v, true)
}

func decode(w http.ResponseWriter, r *http.Request, v any, allowEmpty bool) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if allowEmpty && errors.Is(err, io.EOF) {
			return nil
		}
		return &ledger.Error{Code: ledger.CodeInvalid, Detail: "request body: " + err.Error()}
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return &ledger.Error{Code: ledger.CodeInvalid, Detail: "request body must be a single JSON object"}
	}
	return nil
}

var statusByCode = map[ledger.Code]int{
	ledger.CodeInvalid:            http.StatusBadRequest,
	ledger.CodeNotFound:           http.StatusNotFound,
	ledger.CodeInsufficientFunds:  http.StatusUnprocessableEntity,
	ledger.CodeCurrencyMismatch:   http.StatusUnprocessableEntity,
	ledger.CodeSameAccount:        http.StatusUnprocessableEntity,
	ledger.CodeHoldNotActive:      http.StatusConflict,
	ledger.CodeCaptureExceedsHold: http.StatusUnprocessableEntity,
}

var titleByCode = map[ledger.Code]string{
	ledger.CodeInvalid:            "Invalid request",
	ledger.CodeNotFound:           "Not found",
	ledger.CodeInsufficientFunds:  "Insufficient funds",
	ledger.CodeCurrencyMismatch:   "Currency mismatch",
	ledger.CodeSameAccount:        "Same account",
	ledger.CodeHoldNotActive:      "Hold not active",
	ledger.CodeCaptureExceedsHold: "Capture exceeds hold",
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

func (s *server) handleCreateAccount(w http.ResponseWriter, r *http.Request) {
	var req ledger.NewAccount
	if err := decodeBody(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	a, err := s.ledger.CreateAccount(r.Context(), req)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, a)
}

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

func (s *server) handleTransfer(w http.ResponseWriter, r *http.Request) {
	var req ledger.TransferRequest
	if err := decodeBody(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	txn, err := s.ledger.Transfer(r.Context(), req)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, txn)
}

func (s *server) handleGetTransaction(w http.ResponseWriter, r *http.Request) {
	txn, err := s.ledger.Transaction(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, txn)
}

func (s *server) handleCreateHold(w http.ResponseWriter, r *http.Request) {
	var req ledger.HoldRequest
	if err := decodeBody(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	h, err := s.ledger.CreateHold(r.Context(), req)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, h)
}

func (s *server) handleGetHold(w http.ResponseWriter, r *http.Request) {
	h, err := s.ledger.Hold(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, h)
}

type captureRequest struct {
	Amount int64 `json:"amount"`
}

func (s *server) handleCaptureHold(w http.ResponseWriter, r *http.Request) {
	var req captureRequest
	if err := decodeOptionalBody(w, r, &req); err != nil {
		s.writeError(w, r, err)
		return
	}
	txn, err := s.ledger.CaptureHold(r.Context(), r.PathValue("id"), req.Amount)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, txn)
}

func (s *server) handleReleaseHold(w http.ResponseWriter, r *http.Request) {
	if err := decodeOptionalBody(w, r, &struct{}{}); err != nil {
		s.writeError(w, r, err)
		return
	}
	h, err := s.ledger.ReleaseHold(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, h)
}
