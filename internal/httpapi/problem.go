package httpapi

import (
	"encoding/json"
	"net/http"
)

// problem is an RFC 9457 problem details body, extended with a stable
// machine-readable code.
type problem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

const problemTypeBase = "https://ledger.example/errors/"

func newProblem(status int, code, title, detail string) problem {
	return problem{
		Type:   problemTypeBase + code,
		Title:  title,
		Status: status,
		Code:   code,
		Detail: detail,
	}
}

func writeProblem(w http.ResponseWriter, p problem) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
