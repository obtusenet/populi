// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

// Package authtest is a fake of signet's validation API, for tests.
//
// It answers POST /api/v1/validate the way signet 0.13.25 does
// (references/SIGNET-API.md §4.11): the X-API-Key header names a
// registered client, the cookie travels in the JSON body or the Cookie
// header with the body winning, and the failures carry the error texts
// the contract lists.  Nothing outside tests imports it.
package authtest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// Key is the API key the fake accepts unless told otherwise.
const Key = "sk_test"

// Signet is a running fake.
type Signet struct {
	*httptest.Server

	// Valid says whether a session is accepted.  It starts true.
	Valid atomic.Bool
	// Limited makes every call answer 429, as signet does over the
	// client's api_rate_limit.
	Limited atomic.Bool
	// Calls counts the validation calls.
	Calls atomic.Int64

	mu sync.Mutex
	// key is the API key that is accepted.
	key string
	// user is who a valid session belongs to.
	user string
	// method is the sign-in method a valid session reports.
	method string
	// claims is the claims a valid session reports, as JSON; empty
	// leaves the key out of the answer.
	claims string
	// last is what the last call carried.
	last Call
}

// Call is what one validation call carried.
type Call struct {
	Method string
	Path   string
	Key    string
	// Cookie is the cookie the fake took, from the body or the header.
	Cookie string
	// FromBody says the cookie came from the JSON body.
	FromBody    bool
	ContentType string
}

// New starts a fake over plain HTTP.
func New(t *testing.T) *Signet {
	t.Helper()
	s := newSignet()
	s.Server = httptest.NewServer(s)
	t.Cleanup(s.Close)
	return s
}

// NewTLS starts a fake over https, with the certificate httptest makes:
// signed by no store anybody trusts, which is what a self-signed
// backend looks like from here.
func NewTLS(t *testing.T) *Signet {
	t.Helper()
	s := newSignet()
	s.Server = httptest.NewTLSServer(s)
	t.Cleanup(s.Close)
	return s
}

func newSignet() *Signet {
	s := &Signet{key: Key, user: "alice", method: "password", claims: "{}"}
	s.Valid.Store(true)
	return s
}

// ValidateURL is the address of the validation API.
func (s *Signet) ValidateURL() string { return s.URL + "/api/v1/validate" }

// SetUser sets who a valid session belongs to.
func (s *Signet) SetUser(user string) {
	s.mu.Lock()
	s.user = user
	s.mu.Unlock()
}

// SetMethod sets the sign-in method a valid session reports.
func (s *Signet) SetMethod(method string) {
	s.mu.Lock()
	s.method = method
	s.mu.Unlock()
}

// SetClaims sets the claims a valid session reports, written as JSON,
// so any shape can be sent: `{"role":"editor"}`, `{"role":["a"]}`,
// `{"role":null}`.  An empty string leaves claims out of the answer.
func (s *Signet) SetClaims(raw string) {
	s.mu.Lock()
	s.claims = raw
	s.mu.Unlock()
}

// SetRole sets claims.role to one string, as a claims hook would.
func (s *Signet) SetRole(role string) {
	b, _ := json.Marshal(map[string]string{"role": role})
	s.SetClaims(string(b))
}

// SetKey sets the API key the fake accepts, as a client-revoke and a
// new client-add would.
func (s *Signet) SetKey(key string) {
	s.mu.Lock()
	s.key = key
	s.mu.Unlock()
}

// Last is what the last call carried.
func (s *Signet) Last() Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func refuse(w http.ResponseWriter, status int, msg string) {
	answer(w, status, map[string]any{"valid": false, "error": msg})
}

// ServeHTTP answers the validation API.
func (s *Signet) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api/v1/validate" {
		http.NotFound(w, r)
		return
	}
	s.Calls.Add(1)
	call := Call{Method: r.Method, Path: r.URL.Path, Key: r.Header.Get("X-API-Key"),
		ContentType: r.Header.Get("Content-Type")}
	// The cookie: the body wins when both are present.
	if c, err := r.Cookie("session"); err == nil {
		call.Cookie = c.Value
	}
	if b, _ := io.ReadAll(io.LimitReader(r.Body, 128<<10)); len(b) > 0 {
		var in struct {
			Cookie string `json:"cookie"`
		}
		if err := json.Unmarshal(b, &in); err != nil {
			s.record(call)
			refuse(w, http.StatusBadRequest, "invalid request body")
			return
		}
		if in.Cookie != "" {
			_, value, _ := strings.Cut(in.Cookie, "=")
			call.Cookie, call.FromBody = value, true
		}
	}
	s.record(call)

	s.mu.Lock()
	key, user, method, claims := s.key, s.user, s.method, s.claims
	s.mu.Unlock()
	switch {
	case r.Method != http.MethodPost:
		refuse(w, http.StatusMethodNotAllowed, "Method not allowed")
	case call.Key == "":
		refuse(w, http.StatusUnauthorized, "X-API-Key header required")
	case call.Key != key:
		refuse(w, http.StatusUnauthorized, "invalid API key")
	case s.Limited.Load():
		refuse(w, http.StatusTooManyRequests, "rate limit exceeded")
	case call.Cookie == "":
		refuse(w, http.StatusUnauthorized, "no session cookie")
	case !s.Valid.Load():
		refuse(w, http.StatusUnauthorized, "session not found")
	default:
		out := map[string]any{"valid": true, "user": user, "method": method}
		if claims != "" {
			out["claims"] = json.RawMessage(claims)
		}
		answer(w, http.StatusOK, out)
	}
}

func (s *Signet) record(c Call) {
	s.mu.Lock()
	s.last = c
	s.mu.Unlock()
}
