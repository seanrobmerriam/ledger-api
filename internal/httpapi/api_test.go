package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/seanrobmerriam/ledger-api/internal/httpapi"
	"github.com/seanrobmerriam/ledger-api/internal/ledger"
)

type client struct {
	t   *testing.T
	url string
}

func newClient(t *testing.T) *client {
	t.Helper()
	l, err := ledger.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.New(httpapi.Config{Ledger: l}))
	t.Cleanup(func() {
		srv.Close()
		if err := l.CheckInvariants(context.Background()); err != nil {
			t.Errorf("invariants broken after test: %v", err)
		}
		l.Close()
	})
	return &client{t: t, url: srv.URL}
}

type response struct {
	status int
	header http.Header
	body   []byte
}

func (r response) decode(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.body, v); err != nil {
		t.Fatalf("decode %s: %v", r.body, err)
	}
}

func (c *client) do(method, path string, body any, headers ...string) response {
	c.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = bytes.NewBufferString(b)
	default:
		buf, err := json.Marshal(b)
		if err != nil {
			c.t.Fatal(err)
		}
		rd = bytes.NewReader(buf)
	}
	req, err := http.NewRequest(method, c.url+path, rd)
	if err != nil {
		c.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return response{status: res.StatusCode, header: res.Header, body: out}
}

func (c *client) account(name, currency string, allowNegative bool) ledger.Account {
	c.t.Helper()
	res := c.do("POST", "/v1/accounts", map[string]any{
		"name": name, "currency": currency, "allow_negative": allowNegative,
	})
	if res.status != http.StatusCreated {
		c.t.Fatalf("create account: status %d body %s", res.status, res.body)
	}
	var a ledger.Account
	res.decode(c.t, &a)
	return a
}

func (c *client) transfer(from, to string, amount int64) ledger.Transaction {
	c.t.Helper()
	res := c.do("POST", "/v1/transfers", map[string]any{
		"from": from, "to": to, "amount": amount, "currency": "USD",
	})
	if res.status != http.StatusCreated {
		c.t.Fatalf("transfer: status %d body %s", res.status, res.body)
	}
	var txn ledger.Transaction
	res.decode(c.t, &txn)
	return txn
}

func wantProblem(t *testing.T, res response, status int, code string) {
	t.Helper()
	if res.status != status {
		t.Fatalf("status = %d, want %d (body %s)", res.status, status, res.body)
	}
	if ct := res.header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json", ct)
	}
	var p struct {
		Code   string `json:"code"`
		Status int    `json:"status"`
		Type   string `json:"type"`
	}
	res.decode(t, &p)
	if p.Code != code || p.Status != status || p.Type == "" {
		t.Fatalf("problem = %+v, want code %s status %d", p, code, status)
	}
}

func TestAccountLifecycle(t *testing.T) {
	c := newClient(t)
	a := c.account("Alice", "USD", false)

	res := c.do("GET", "/v1/accounts/"+a.ID, nil)
	if res.status != http.StatusOK {
		t.Fatalf("status = %d", res.status)
	}
	var got ledger.Account
	res.decode(t, &got)
	if got.ID != a.ID || got.Name != "Alice" || got.Currency != "USD" || got.Available != 0 {
		t.Fatalf("got %+v", got)
	}

	wantProblem(t, c.do("GET", "/v1/accounts/acct_missing", nil), http.StatusNotFound, "not_found")
	wantProblem(t, c.do("POST", "/v1/accounts", map[string]any{"name": "x", "currency": "dollars"}),
		http.StatusBadRequest, "invalid_request")
}

func TestTransferEndToEnd(t *testing.T) {
	c := newClient(t)
	funding := c.account("Funding", "USD", true)
	alice := c.account("Alice", "USD", false)
	cafe := c.account("Cafe", "USD", false)

	c.transfer(funding.ID, alice.ID, 1_000)
	txn := c.transfer(alice.ID, cafe.ID, 450)

	res := c.do("GET", "/v1/transactions/"+txn.ID, nil)
	var got ledger.Transaction
	res.decode(t, &got)
	if res.status != http.StatusOK || len(got.Entries) != 2 {
		t.Fatalf("status %d transaction %+v", res.status, got)
	}

	var a ledger.Account
	c.do("GET", "/v1/accounts/"+alice.ID, nil).decode(t, &a)
	if a.Posted != 550 || a.Available != 550 {
		t.Fatalf("alice = %+v, want 550 posted and available", a)
	}

	wantProblem(t, c.do("POST", "/v1/transfers", map[string]any{
		"from": alice.ID, "to": cafe.ID, "amount": 10_000, "currency": "USD",
	}), http.StatusUnprocessableEntity, "insufficient_funds")
	wantProblem(t, c.do("POST", "/v1/transfers", map[string]any{
		"from": alice.ID, "to": alice.ID, "amount": 1, "currency": "USD",
	}), http.StatusUnprocessableEntity, "same_account")
	wantProblem(t, c.do("POST", "/v1/transfers", map[string]any{
		"from": alice.ID, "to": cafe.ID, "amount": 1, "currency": "EUR",
	}), http.StatusUnprocessableEntity, "currency_mismatch")
	wantProblem(t, c.do("GET", "/v1/transactions/txn_missing", nil), http.StatusNotFound, "not_found")
}

func TestRequestBodyValidation(t *testing.T) {
	c := newClient(t)
	cases := map[string]string{
		"malformed JSON":   `{"from":`,
		"fractional cents": `{"from":"a","to":"b","amount":4.5,"currency":"USD"}`,
		"unknown field":    `{"from":"a","to":"b","amount":4,"currency":"USD","memo":"x"}`,
		"trailing data":    `{"from":"a","to":"b","amount":4,"currency":"USD"} {}`,
		"amount as string": `{"from":"a","to":"b","amount":"4","currency":"USD"}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			wantProblem(t, c.do("POST", "/v1/transfers", body), http.StatusBadRequest, "invalid_request")
		})
	}
}

func TestEntriesEndpoint(t *testing.T) {
	c := newClient(t)
	funding := c.account("Funding", "USD", true)
	alice := c.account("Alice", "USD", false)
	for i := int64(1); i <= 3; i++ {
		c.transfer(funding.ID, alice.ID, i)
	}

	var page struct {
		Data []ledger.Entry `json:"data"`
		Next string         `json:"next"`
	}
	res := c.do("GET", "/v1/accounts/"+alice.ID+"/entries?limit=2", nil)
	res.decode(t, &page)
	if res.status != http.StatusOK || len(page.Data) != 2 || page.Data[0].Amount != 3 || page.Next == "" {
		t.Fatalf("status %d page %+v", res.status, page)
	}

	res = c.do("GET", "/v1/accounts/"+alice.ID+"/entries?limit=2&after="+page.Next, nil)
	page.Next = "unchanged"
	res.decode(t, &page)
	if len(page.Data) != 1 || page.Data[0].Amount != 1 || page.Next != "" {
		t.Fatalf("second page %+v", page)
	}

	wantProblem(t, c.do("GET", "/v1/accounts/"+alice.ID+"/entries?limit=abc", nil), http.StatusBadRequest, "invalid_request")
	wantProblem(t, c.do("GET", "/v1/accounts/"+alice.ID+"/entries?limit=500", nil), http.StatusBadRequest, "invalid_request")
}
