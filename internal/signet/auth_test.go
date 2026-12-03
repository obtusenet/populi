// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package signet

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/obtusenet/populi/internal/signet/authtest"
)

// validator is a validator for the fake, with the key it accepts.
func validator(s *authtest.Signet, cache time.Duration) *Validator {
	return New(s.ValidateURL(), "session", authtest.Key, time.Second, cache, true)
}

// withCookie is a request from a browser holding the session cookie.
func withCookie(value string) *http.Request {
	req := httptest.NewRequest("GET", "/api/pages", nil)
	if value != "" {
		req.AddCookie(&http.Cookie{Name: "session", Value: value})
	}
	return req
}

func TestValidateAcceptsAGoodSession(t *testing.T) {
	s := authtest.New(t)
	if _, err := validator(s, 0).Validate(withCookie("abc")); err != nil {
		t.Fatalf("the session was refused: %v", err)
	}
}

// The call is the one signet offers a registered client (SIGNET-API
// §4.11): a POST, the client's key in X-API-Key, and the cookie in the
// JSON body, which wins over the Cookie header when both are present.
func TestTheCallIsTheRegisteredClientsCall(t *testing.T) {
	s := authtest.New(t)
	if _, err := validator(s, 0).Validate(withCookie("abc")); err != nil {
		t.Fatal(err)
	}
	got := s.Last()
	if got.Method != http.MethodPost || got.Path != "/api/v1/validate" {
		t.Errorf("call = %s %s", got.Method, got.Path)
	}
	if got.Key != authtest.Key {
		t.Errorf("X-API-Key = %q", got.Key)
	}
	if !got.FromBody || got.Cookie != "abc" {
		t.Errorf("the cookie did not travel in the body: %+v", got)
	}
	if got.ContentType != "application/json" {
		t.Errorf("Content-Type = %q", got.ContentType)
	}
}

// The answer says who the session belongs to, and how they signed in.
func TestTheSessionNamesTheUser(t *testing.T) {
	s := authtest.New(t)
	s.SetUser("a@example.com")
	s.SetMethod("password+totp")
	session, err := validator(s, 0).Validate(withCookie("abc"))
	if err != nil {
		t.Fatal(err)
	}
	if session.User != "a@example.com" {
		t.Errorf("user = %q", session.User)
	}
	if session.Method != "password+totp" {
		t.Errorf("method = %q", session.Method)
	}
}

func TestValidateRefusesABadSession(t *testing.T) {
	s := authtest.New(t)
	s.Valid.Store(false)
	_, err := validator(s, 0).Validate(withCookie("abc"))
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("err = %v, want ErrInvalid", err)
	}
}

func TestValidateWithoutACookie(t *testing.T) {
	s := authtest.New(t)
	_, err := validator(s, 0).Validate(withCookie(""))
	if !errors.Is(err, ErrNoCookie) {
		t.Errorf("err = %v, want ErrNoCookie", err)
	}
	if s.Calls.Load() != 0 {
		t.Error("signet was asked about a request with no cookie")
	}
}

// signet answers 401 for a bad key as it does for a bad session.  A bad
// key is the server's fault: sending the visitor to sign in again would
// not fix it, and would go round in a loop.
func TestABadKeyIsAMisconfiguration(t *testing.T) {
	s := authtest.New(t)
	for name, key := range map[string]string{"wrong key": "sk_wrong", "no key": ""} {
		v := New(s.ValidateURL(), "session", key, time.Second, 0, true)
		_, err := v.Validate(withCookie("abc"))
		if !errors.Is(err, ErrMisconfigured) {
			t.Errorf("%s: err = %v, want ErrMisconfigured", name, err)
		}
		if errors.Is(err, ErrInvalid) {
			t.Errorf("%s: a bad key reads as a bad session", name)
		}
	}
}

// Over the client's budget, signet answers 429.  That is not a verdict
// on the session: the backend is unavailable for now.
func TestARateLimitIsUnavailable(t *testing.T) {
	s := authtest.New(t)
	s.Limited.Store(true)
	_, err := validator(s, 0).Validate(withCookie("abc"))
	if !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
}

func TestValidateCachesAGoodAnswer(t *testing.T) {
	s := authtest.New(t)
	v := validator(s, time.Minute)
	for i := 0; i < 5; i++ {
		if _, err := v.Validate(withCookie("abc")); err != nil {
			t.Fatalf("the session was refused: %v", err)
		}
	}
	if s.Calls.Load() != 1 {
		t.Errorf("signet was asked %d times, want 1: the answer is cached", s.Calls.Load())
	}
}

func TestAFailureIsNeverCached(t *testing.T) {
	s := authtest.New(t)
	v := validator(s, time.Minute)
	for name, set := range map[string]func(bool){
		"a bad session": func(on bool) { s.Valid.Store(!on) },
		"a rate limit":  func(on bool) { s.Limited.Store(on) },
	} {
		set(true)
		before := s.Calls.Load()
		for i := 0; i < 3; i++ {
			if _, err := v.Validate(withCookie("failing")); err == nil {
				t.Fatalf("%s: accepted", name)
			}
		}
		if got := s.Calls.Load() - before; got != 3 {
			t.Errorf("%s: signet was asked %d times, want 3: a failure is not cached", name, got)
		}
		set(false)
	}
}

func TestARevokedSessionIsRefusedAfterTheCache(t *testing.T) {
	s := authtest.New(t)
	v := validator(s, 20*time.Millisecond)
	if _, err := v.Validate(withCookie("abc")); err != nil {
		t.Fatal(err)
	}
	s.Valid.Store(false)
	time.Sleep(40 * time.Millisecond)
	if _, err := v.Validate(withCookie("abc")); !errors.Is(err, ErrInvalid) {
		t.Errorf("a revoked session was still accepted: %v", err)
	}
}

// ValidateNow asks signet even when a good answer is fresh: publishing
// must not act on a session that was revoked a moment ago.
func TestValidateNowSkipsTheCache(t *testing.T) {
	s := authtest.New(t)
	v := validator(s, time.Minute)
	if _, err := v.Validate(withCookie("abc")); err != nil {
		t.Fatal(err)
	}
	s.Valid.Store(false)
	if _, err := v.Validate(withCookie("abc")); err != nil {
		t.Fatalf("the cached answer was not used: %v", err)
	}
	if _, err := v.ValidateNow(withCookie("abc")); !errors.Is(err, ErrInvalid) {
		t.Errorf("ValidateNow used the cache: %v", err)
	}
}

func TestAnUnreachableBackendIsUnavailable(t *testing.T) {
	s := authtest.New(t)
	url := s.ValidateURL()
	s.Close()
	v := New(url, "session", authtest.Key, time.Second, 0, true)
	_, err := v.Validate(withCookie("abc"))
	if !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
}

// Any other answer — a server error, a method signet does not take, a
// body it cannot read — is not proof that the session is good, and not
// proof that it is bad either.
func TestAnUnwellBackendIsUnavailable(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusBadRequest, http.StatusForbidden} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			w.Write([]byte(`{"valid":false,"error":"something"}`))
		}))
		v := New(srv.URL+"/api/v1/validate", "session", authtest.Key, time.Second, 0, true)
		_, err := v.Validate(withCookie("abc"))
		if !errors.Is(err, ErrUnavailable) {
			t.Errorf("%d: err = %v, want ErrUnavailable", status, err)
		}
		srv.Close()
	}
}

func TestNoValidatorMeansNoCheck(t *testing.T) {
	var v *Validator
	if _, err := v.Validate(withCookie("")); err != nil {
		t.Errorf("a nil validator refused: %v", err)
	}
	if v.Enabled() {
		t.Error("a nil validator says it is enabled")
	}
}

// While the certificate is checked, a backend whose certificate no
// trust store knows stops the check: the session is not refused, the
// backend simply cannot be reached.
func TestVerifyTLSRefusesAnUntrustedCertificate(t *testing.T) {
	s := authtest.NewTLS(t)
	v := New(s.ValidateURL(), "session", authtest.Key, time.Second, 0, true)
	_, err := v.Validate(withCookie("abc"))
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable for an untrusted certificate", err)
	}
}

// Written no, any certificate is taken, and the session gets checked
// after all.
func TestVerifyTLSNoTakesAnyCertificate(t *testing.T) {
	s := authtest.NewTLS(t)
	v := New(s.ValidateURL(), "session", authtest.Key, time.Second, 0, false)
	if !v.InsecureTLS {
		t.Fatal("the validator did not take the telling")
	}
	session, err := v.Validate(withCookie("abc"))
	if err != nil {
		t.Fatalf("the session was refused: %v", err)
	}
	if session.User != "alice" {
		t.Errorf("user = %q", session.User)
	}
}

// The word says nothing about a plain http backend: there is no TLS
// there, and the check goes on as it always did.
func TestVerifyTLSMeansNothingForPlainHTTP(t *testing.T) {
	s := authtest.New(t)
	v := New(s.ValidateURL(), "session", authtest.Key, time.Second, 0, false)
	if v.InsecureTLS {
		t.Fatal("verify_tls: no was taken on a plain http backend")
	}
	if _, err := v.Validate(withCookie("abc")); err != nil {
		t.Fatalf("the session was refused: %v", err)
	}
}

// The cache keeps only answers that are still good: one entry per
// cookie ever seen would grow without end.
func TestTheCacheForgetsExpiredSessions(t *testing.T) {
	s := authtest.New(t)
	v := validator(s, 20*time.Millisecond)
	for i := 0; i < 50; i++ {
		if _, err := v.Validate(withCookie("cookie-" + string(rune('A'+i)))); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(40 * time.Millisecond)
	if _, err := v.Validate(withCookie("fresh")); err != nil {
		t.Fatal(err)
	}
	v.mu.Lock()
	n := len(v.cached)
	v.mu.Unlock()
	if n != 1 {
		t.Errorf("the cache holds %d entries, want 1: the expired ones stay", n)
	}
}

// A cache of zero means every request asks signet.
func TestNoCacheAsksEveryTime(t *testing.T) {
	s := authtest.New(t)
	v := validator(s, 0)
	for i := 0; i < 3; i++ {
		if _, err := v.Validate(withCookie("abc")); err != nil {
			t.Fatal(err)
		}
	}
	if s.Calls.Load() != 3 {
		t.Errorf("signet was asked %d times, want 3", s.Calls.Load())
	}
}
