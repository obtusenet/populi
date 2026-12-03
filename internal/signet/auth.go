// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package signet

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Session is a session that has been checked with the authentication
// service.
type Session struct {
	// User is who the session belongs to.
	User string
	// Method is how the user signed in: password, email_pin, webauthn,
	// or one of those with a second step (password+totp, ...).  It is a
	// fact kept for a later policy; nothing decides on it yet.
	Method string
	// Claims is whatever the authentication service attached to it.
	Claims map[string]any
	// Role is what the user may do, worked out from Claims (RoleOf).
	Role Role
}

// Validator checks a session cookie against the authentication backend.
//
// The backend is signet's validation API, POST /api/v1/validate
// (references/SIGNET-API.md §4.11), and scribe calls it as a registered
// client: the API key that "signet client-add" printed goes in the
// X-API-Key header, so signet knows the caller, logs it by name and
// counts it against the client's budget.
//
// The proxy in front of the server authenticates the user and sends the
// name in X-Forwarded-User.  The browser also holds the session cookie
// the authentication process gave it.  That cookie is the proof, so it
// is worth checking: a session that has been revoked, or one that has
// expired, must not be able to publish.
//
// Every request is checked, and a good answer is trusted for Cache, so a
// burst of requests costs one round trip.  ValidateNow skips the cache
// where the answer has to be current.
type Validator struct {
	// URL is the backend that answers whether a session is good:
	// signet's /api/v1/validate.
	URL string
	// APIKey is the registered client's key, sent as X-API-Key.
	APIKey string
	// Cookie is the name of the session cookie.
	Cookie string
	// Timeout is how long to wait for the backend.
	Timeout time.Duration
	// Cache is how long a successful answer is trusted.
	Cache time.Duration
	// InsecureTLS accepts any certificate when the backend is https.
	// It is false unless the operator wrote verify_tls: no: a
	// backend behind a self-signed certificate is otherwise out of
	// reach.  Nothing changes for a plain http backend, where there
	// is no TLS to check.
	InsecureTLS bool
	// Client is the HTTP client to use.  A nil one is made here.
	Client *http.Client
	// Log, when set, is told the role of every session signet vouches
	// for, once per answer from signet: an answer served from the cache
	// is not logged again.
	Log func(format string, args ...any)

	mu     sync.Mutex
	cached map[string]cacheEntry
}

type cacheEntry struct {
	until   time.Time
	session Session
}

// New returns a validator for the given backend.  verifyTLS says
// whether an https backend's certificate is checked; see
// InsecureTLS for what no means.
func New(url, cookie, apiKey string, timeout, cache time.Duration, verifyTLS bool) *Validator {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if cache < 0 {
		cache = 0
	}
	v := &Validator{
		URL:     url,
		APIKey:  apiKey,
		Cookie:  cookie,
		Timeout: timeout,
		Cache:   cache,
		cached:  map[string]cacheEntry{},
	}
	if !verifyTLS && strings.HasPrefix(strings.ToLower(url), "https://") {
		v.InsecureTLS = true
	}
	return v
}

// httpClient returns the client to speak to the backend with.  One
// made here honours InsecureTLS; a client set by the caller is taken
// as it is.
func (v *Validator) httpClient() *http.Client {
	if v.Client != nil {
		return v.Client
	}
	client := &http.Client{Timeout: v.Timeout}
	if v.InsecureTLS {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		// Written no in the configuration file: the operator has
		// said to take the backend's certificate on trust.
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
		client.Transport = transport
	}
	return client
}

// ErrNoCookie says the request carried no session cookie.
var ErrNoCookie = errors.New("auth: no session cookie")

// ErrInvalid says the backend does not accept the session.
var ErrInvalid = errors.New("auth: the session is not valid")

// ErrMisconfigured says signet refused scribe itself, not the session:
// the API key is missing, unknown or revoked.  Signing in again cannot
// fix it, so it must not send the visitor to the login page.
var ErrMisconfigured = errors.New("auth: signet refused this server's API key")

// ErrUnavailable says the session could not be checked: signet could
// not be reached, answered something unexpected, or is rate-limiting
// this client.  It is no verdict on the session either way.
var ErrUnavailable = errors.New("auth: the session could not be checked")

// keyErrors are the texts signet answers a bad key with.  It uses 401
// for them, as it does for a bad session, so the text is what tells the
// two apart (SIGNET-API §4.11).
var keyErrors = map[string]bool{
	"X-API-Key header required": true,
	"invalid API key":           true,
}

// ErrMismatch says the session and the identity the proxy sent are not
// the same person.
var ErrMismatch = errors.New("auth: the session and the proxy disagree about who this is")

// answer is what the authentication service says about a session.
type answer struct {
	Valid  bool           `json:"valid"`
	User   string         `json:"user"`
	Method string         `json:"method"`
	Claims map[string]any `json:"claims"`
	Error  string         `json:"error"`
}

// Validate checks the session cookie of a request.
//
// A cookie that was checked recently and was good is not checked again
// until the cache runs out.  A failure is never cached: a session that
// has just been revoked must not be able to act on a stale yes.
func (v *Validator) Validate(r *http.Request) (Session, error) {
	if v == nil || v.URL == "" {
		return Session{}, nil
	}
	return v.validate(r, false)
}

// ValidateNow checks the session with the authentication service, even
// if the last answer is still fresh.  It is used where the answer has
// to be current: publishing, for one.
func (v *Validator) ValidateNow(r *http.Request) (Session, error) {
	if v == nil || v.URL == "" {
		return Session{}, nil
	}
	return v.validate(r, true)
}

// Enabled says whether there is anything to check.
func (v *Validator) Enabled() bool {
	return v != nil && v.URL != ""
}

func (v *Validator) validate(r *http.Request, fresh bool) (Session, error) {
	cookie, err := r.Cookie(v.Cookie)
	if err != nil || cookie.Value == "" {
		return Session{}, ErrNoCookie
	}

	key := hash(cookie.Value)
	if !fresh {
		v.mu.Lock()
		entry, ok := v.cached[key]
		v.mu.Unlock()
		if ok && time.Now().Before(entry.until) {
			return entry.session, nil
		}
	}

	session, err := v.check(r.Context(), cookie.Value)
	if err != nil {
		// A failure is not remembered, so the next request tries again.
		return Session{}, err
	}

	if v.Cache > 0 {
		now := time.Now()
		v.mu.Lock()
		// Expired answers are dropped as new ones come in, so the cache
		// holds the sessions that are in use, not every one ever seen.
		for k, e := range v.cached {
			if !now.Before(e.until) {
				delete(v.cached, k)
			}
		}
		v.cached[key] = cacheEntry{until: now.Add(v.Cache), session: session}
		v.mu.Unlock()
	}
	return session, nil
}

// check asks signet about the session.
//
// The cookie goes in the JSON body rather than the Cookie header: signet
// takes either and prefers the body when both are present, so there is
// one place it comes from.
func (v *Validator) check(ctx context.Context, value string) (Session, error) {
	ctx, cancel := context.WithTimeout(ctx, v.Timeout)
	defer cancel()

	body, err := json.Marshal(map[string]string{"cookie": v.Cookie + "=" + value})
	if err != nil {
		return Session{}, fmt.Errorf("auth: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.URL, bytes.NewReader(body))
	if err != nil {
		return Session{}, fmt.Errorf("auth: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-API-Key", v.APIKey)

	res, err := v.httpClient().Do(req)
	if err != nil {
		return Session{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return Session{}, fmt.Errorf("%w: the answer could not be read: %v", ErrUnavailable, err)
	}
	var a answer
	jsonErr := json.Unmarshal(raw, &a)

	switch {
	case res.StatusCode == http.StatusOK:
		if jsonErr != nil {
			return Session{}, fmt.Errorf("%w: the answer could not be understood: %v", ErrUnavailable, jsonErr)
		}
		if !a.Valid {
			return Session{}, ErrInvalid
		}
		role, how := RoleOf(a.Claims)
		if v.Log != nil {
			v.Log("auth: %s: %s", a.User, how)
		}
		return Session{User: a.User, Method: a.Method, Claims: a.Claims, Role: role}, nil
	case res.StatusCode == http.StatusUnauthorized && keyErrors[a.Error]:
		return Session{}, fmt.Errorf("%w: %s", ErrMisconfigured, a.Error)
	case res.StatusCode == http.StatusUnauthorized:
		return Session{}, ErrInvalid
	case res.StatusCode == http.StatusTooManyRequests:
		return Session{}, fmt.Errorf("%w: signet is rate-limiting this client", ErrUnavailable)
	default:
		// signet is unwell, or was asked something it does not take.
		// That is not proof the session is good, nor that it is bad.
		detail := res.Status
		if a.Error != "" {
			detail += ": " + a.Error
		}
		return Session{}, fmt.Errorf("%w: %s", ErrUnavailable, detail)
	}
}

// Invalidate forgets a cached session, so the next request checks it
// again.
func (v *Validator) Invalidate(r *http.Request) {
	if v == nil || v.Cookie == "" {
		return
	}
	cookie, err := r.Cookie(v.Cookie)
	if err != nil {
		return
	}
	v.mu.Lock()
	delete(v.cached, hash(cookie.Value))
	v.mu.Unlock()
}

// hash is the cache key of a session.  The token itself is not kept:
// a hash of it is enough to find the entry again.
func hash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:8])
}

// CookieName returns the configured cookie name.
func CookieName(cfgCookie string) string {
	return strings.TrimSpace(cfgCookie)
}
