// Package httpapi exposes the ledger over HTTP and JSON.
package httpapi

import (
	"log/slog"
	"net/http"

	"github.com/seanrobmerriam/ledger-api/internal/ledger"
)

// Config holds the server's dependencies.
type Config struct {
	Ledger *ledger.Ledger
	Logger *slog.Logger
}

type server struct {
	ledger *ledger.Ledger
	log    *slog.Logger
	mux    *http.ServeMux
}

// New returns an http.Handler serving the ledger API.
func New(cfg Config) http.Handler {
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &server{ledger: cfg.Ledger, log: log, mux: http.NewServeMux()}
	s.routes()
	return s
}

func (s *server) routes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)

	s.mux.HandleFunc("POST /v1/accounts", s.write(opCreateAccount))
	s.mux.HandleFunc("GET /v1/accounts/{id}", s.handleGetAccount)
	s.mux.HandleFunc("GET /v1/accounts/{id}/entries", s.handleListEntries)
	s.mux.HandleFunc("POST /v1/transfers", s.write(opTransfer))
	s.mux.HandleFunc("GET /v1/transactions/{id}", s.handleGetTransaction)
	s.mux.HandleFunc("POST /v1/holds", s.write(opCreateHold))
	s.mux.HandleFunc("GET /v1/holds/{id}", s.handleGetHold)
	s.mux.HandleFunc("POST /v1/holds/{id}/capture", s.write(opCaptureHold))
	s.mux.HandleFunc("POST /v1/holds/{id}/release", s.write(opReleaseHold))
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// mux.Handler is only used to detect an unmatched route; ServeMux.ServeHTTP
	// below is what fills in r.PathValue.
	if _, pattern := s.mux.Handler(r); pattern == "" {
		// Unknown route or wrong method: answer in problem+json rather than
		// the mux's plain-text default.
		writeProblem(w, newProblem(http.StatusNotFound, "not_found", "Not found",
			"no route for "+r.Method+" "+r.URL.Path))
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
