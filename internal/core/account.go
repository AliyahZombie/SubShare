package core

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
)

// Session exposes only the user-facing SubShare API. No generic URL, key or
// server-supplied error body is exported over the desktop bridge.
type Session struct {
	origin string
	key    string
	client *http.Client
}

func (*Session) String() string   { return "[SubShare session]" }
func (*Session) GoString() string { return "[SubShare session]" }

type Account struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
	Disabled bool   `json:"disabled"`
}

type Wallet struct {
	Currency  string `json:"currency"`
	Available string `json:"available_nanos"`
	Posted    string `json:"posted_nanos"`
	Holds     string `json:"open_holds_nanos"`
	Version   string `json:"version"`
}

type Attempt struct {
	ID           string `json:"id"`
	Model        string `json:"model"`
	Route        string `json:"route"`
	State        string `json:"state"`
	ErrorCode    string `json:"error_code"`
	Metering     string `json:"metering_state"`
	Source       string `json:"source"`
	Completeness string `json:"completeness"`
	Bytes        int64  `json:"bytes_received"`
}
type Attempts struct {
	Attempts []Attempt `json:"attempts"`
}

type Entry struct {
	ID        string `json:"id"`
	Delta     string `json:"delta_nanos"`
	After     string `json:"after_nanos"`
	Before    string `json:"before_nanos"`
	Currency  string `json:"currency"`
	Reason    string `json:"reason"`
	Version   string `json:"version"`
	CreatedAt int64  `json:"created_at"`
}
type Ledger struct {
	Entries []Entry `json:"entries"`
	Next    string  `json:"next_before_version"`
}

type Settlement struct {
	Revision     int64      `json:"revision"`
	Charge       string     `json:"charge_nanos"`
	Delta        string     `json:"delta_nanos"`
	CreatedAt    int64      `json:"created_at"`
	Source       string     `json:"source"`
	Completeness string     `json:"completeness"`
	Usage        TokenUsage `json:"usage"`
}
type TokenUsage struct {
	Total    *int64 `json:"total"`
	Input    *int64 `json:"input"`
	Output   *int64 `json:"output"`
	Cache    *int64 `json:"cache_read"`
	Thoughts *int64 `json:"thoughts"`
}
type Reservation struct {
	ID       string   `json:"attempt_id"`
	Phase    string   `json:"phase"`
	Charge   string   `json:"charge_nanos"`
	Hold     string   `json:"hold_nanos"`
	Revision int64    `json:"revision"`
	Snapshot Snapshot `json:"snapshot"`
}
type Snapshot struct {
	Currency   string `json:"currency"`
	Multiplier string `json:"multiplier"`
}
type Bill struct {
	Reservation Reservation  `json:"reservation"`
	Settlements []Settlement `json:"settlements"`
}
type Pool struct {
	Available int `json:"available_credentials"`
}
type Catalog struct {
	Models []string `json:"models"`
}

var attemptID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func validMoney(values ...string) bool {
	for _, v := range values {
		if _, e := strconv.ParseInt(v, 10, 64); e != nil {
			return false
		}
	}
	return true
}
func (s *Session) Me(ctx context.Context) (Account, error) {
	var v Account
	if err := s.request(ctx, http.MethodGet, "/api/me", &v); err != nil {
		return Account{}, err
	}
	if v.ID == "" || !validLabel(v.Username) || v.Disabled {
		return Account{}, errors.New("invalid_account: expected an enabled SubShare account")
	}
	return v, nil
}
func (s *Session) Balance(ctx context.Context) (Wallet, error) {
	var v Wallet
	if err := s.request(ctx, http.MethodGet, "/api/me/wallet", &v); err != nil {
		return Wallet{}, err
	}
	if !validMoney(v.Available, v.Posted, v.Holds) || (v.Currency != "CNY" && v.Currency != "USD") {
		return Wallet{}, errors.New("invalid_wallet: missing balance or unsupported currency")
	}
	return v, nil
}
func (s *Session) Requests(ctx context.Context) (Attempts, error) {
	var a Attempts
	if err := s.request(ctx, http.MethodGet, "/api/attempts", &a); err != nil {
		return Attempts{}, err
	}
	if a.Attempts == nil {
		a.Attempts = []Attempt{}
	}
	return a, nil
}
func (s *Session) Ledger(ctx context.Context, before string) (Ledger, error) {
	path := "/api/me/ledger?limit=100"
	if before != "" {
		n, e := strconv.ParseInt(before, 10, 64)
		if e != nil || n < 1 {
			return Ledger{}, errors.New("invalid_cursor: expected a positive wallet version")
		}
		path += "&before_version=" + strconv.FormatInt(n, 10)
	}
	var page Ledger
	if err := s.request(ctx, http.MethodGet, path, &page); err != nil {
		return Ledger{}, err
	}
	if page.Entries == nil {
		page.Entries = []Entry{}
	}
	for _, item := range page.Entries {
		if !validMoney(item.Delta, item.After, item.Before) || (item.Currency != "CNY" && item.Currency != "USD") {
			return Ledger{}, errors.New("invalid_ledger: expected integer nano-amounts and currency")
		}
	}
	if page.Next != "" {
		n, err := strconv.ParseInt(page.Next, 10, 64)
		prev, _ := strconv.ParseInt(before, 10, 64)
		if err != nil || n <= 0 || (prev > 0 && n >= prev) {
			return Ledger{}, errors.New("invalid_page: ledger cursor did not advance")
		}
	}
	return page, nil
}
func (s *Session) Bill(ctx context.Context, id string) (Bill, error) {
	if !attemptID.MatchString(id) {
		return Bill{}, errors.New("invalid_attempt: bill requires an attempt ID")
	}
	var b Bill
	if err := s.request(ctx, http.MethodGet, "/api/attempts/"+id+"/bill", &b); err != nil {
		return Bill{}, err
	}
	if b.Reservation.ID != id || (b.Reservation.Snapshot.Currency != "CNY" && b.Reservation.Snapshot.Currency != "USD") || !validMoney(b.Reservation.Charge, b.Reservation.Hold) {
		return Bill{}, errors.New("invalid_bill: reservation is missing or does not match the request")
	}
	if b.Settlements == nil {
		b.Settlements = []Settlement{}
	}
	for _, v := range b.Settlements {
		if !validMoney(v.Charge, v.Delta) {
			return Bill{}, errors.New("invalid_settlement: expected integer amounts")
		}
	}
	return b, nil
}
func (s *Session) Cancel(ctx context.Context, id string) error {
	if !attemptID.MatchString(id) {
		return errors.New("invalid_attempt: cancellation requires a request ID")
	}
	var result struct {
		Requested bool `json:"cancel_requested"`
	}
	if err := s.request(ctx, http.MethodPost, "/api/attempts/"+id+"/cancel", &result); err != nil {
		return err
	}
	if !result.Requested {
		return errors.New("cancel_unconfirmed: server did not confirm cancellation")
	}
	return nil
}
func (s *Session) Pool(ctx context.Context) (Pool, error) {
	var p Pool
	e := s.request(ctx, http.MethodGet, "/api/pool/status", &p)
	if e != nil {
		return Pool{}, e
	}
	return p, nil
}
func (s *Session) Models(ctx context.Context) (Catalog, error) {
	var response struct {
		Models []struct {
			Mapping struct {
				Native string `json:"native"`
			} `json:"mapping"`
		} `json:"models"`
	}
	if e := s.request(ctx, http.MethodGet, "/api/models", &response); e != nil {
		return Catalog{}, e
	}
	out := Catalog{Models: []string{}}
	for _, item := range response.Models {
		if item.Mapping.Native != "" {
			out.Models = append(out.Models, item.Mapping.Native)
		}
	}
	return out, nil
}
