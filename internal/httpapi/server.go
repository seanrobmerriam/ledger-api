// Package httpapi exposes the ledger over HTTP and JSON.
package httpapi

import (
	"log/slog"
	"net/http"
)

// Config holds the server's dependencies.
type Config struct {
	Logger *slog.Logger
}

type server struct {
	log *slog.Logger
	mux *http.ServeMux
}

// New returns an http.Handler serving the ledger API.
func New(cfg Config) http.Handler {
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &server{log: log, mux: http.NewServeMux()}
	s.routes()
	return s
}

func (s *server) routes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealthz)
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h, pattern := s.mux.Handler(r)
	if pattern == "" {
		// Unknown route or wrong method: answer in problem+json rather than
		// the mux's plain-text default.
		writeProblem(w, newProblem(http.StatusNotFound, "not_found", "Not found",
			"no route for "+r.Method+" "+r.URL.Path))
		return
	}
	h.ServeHTTP(w, r)
}

func (s *server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
