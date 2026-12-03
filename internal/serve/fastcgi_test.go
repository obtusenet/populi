// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package serve

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The proxy contract has to hold over FastCGI as it does over HTTP:
// the name of the user arrives in X-Forwarded-User, the path is the
// path, and the body is the body.  These are the things a FastCGI
// proxy could get wrong, and the things the editor would break on.

// userOverFastCGI is the X-Forwarded-User the handler sees for a
// request with these extra parameters.
func userOverFastCGI(t *testing.T, extra map[string]string) string {
	t.Helper()
	var seen string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get("X-Forwarded-User")
		w.Write([]byte("ok"))
	})
	params := map[string]string{
		"REQUEST_METHOD":  "GET",
		"SERVER_PROTOCOL": "HTTP/1.1",
		"HTTP_HOST":       "edit.example.com",
		"REQUEST_URI":     "/api/pages",
	}
	for k, v := range extra {
		params[k] = v
	}
	answer := askOverFastCGI(t, h, fcgiRequest{method: "GET", url: "/api/pages", params: params})
	if answer.status != 200 {
		t.Fatalf("the status is %d", answer.status)
	}
	return seen
}

// The web server's REMOTE_USER, who it logged in, is the name the
// editor is given.
func TestFastCGITakesTheUserFromRemoteUser(t *testing.T) {
	if u := userOverFastCGI(t, map[string]string{"REMOTE_USER": "alice"}); u != "alice" {
		t.Errorf("the handler saw the user %q, want alice", u)
	}
}

// Over FastCGI an HTTP_* parameter is the client's own header (OpenBSD
// httpd passes them all on), so an X-Forwarded-User there is not
// believed.
func TestFastCGIDropsAClientsXForwardedUser(t *testing.T) {
	if u := userOverFastCGI(t, map[string]string{"HTTP_X_FORWARDED_USER": "mallory"}); u != "" {
		t.Errorf("the handler saw the user %q, want none", u)
	}
}

// And with both, the login wins over the header.
func TestFastCGIRemoteUserWinsOverTheHeader(t *testing.T) {
	u := userOverFastCGI(t, map[string]string{
		"REMOTE_USER":           "alice",
		"HTTP_X_FORWARDED_USER": "mallory",
	})
	if u != "alice" {
		t.Errorf("the handler saw the user %q, want alice", u)
	}
}

// The path is the path, so the editor's own absolute API routes match.
func TestFastCGIDeliversThePath(t *testing.T) {
	var seen string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.URL.Path
		w.Write([]byte("ok"))
	})
	askOverFastCGI(t, h, fcgiRequest{
		method: "GET",
		url:    "/api/pages/hello-world",
		params: map[string]string{
			"REQUEST_METHOD":  "GET",
			"SERVER_PROTOCOL": "HTTP/1.1",
			"HTTP_HOST":       "edit.example.com",
			"REQUEST_URI":     "/api/pages/hello-world",
		},
	})
	if seen != "/api/pages/hello-world" {
		t.Errorf("the handler saw the path %q", seen)
	}
}

// The query string comes with it, which is how the search asks.
func TestFastCGIDeliversTheQueryString(t *testing.T) {
	var seen string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.URL.RequestURI()
		w.Write([]byte("ok"))
	})
	askOverFastCGI(t, h, fcgiRequest{
		method: "GET",
		url:    "/api/search?q=hello",
		params: map[string]string{
			"REQUEST_METHOD":  "GET",
			"SERVER_PROTOCOL": "HTTP/1.1",
			"HTTP_HOST":       "edit.example.com",
			"REQUEST_URI":     "/api/search?q=hello",
		},
	})
	if seen != "/api/search?q=hello" {
		t.Errorf("the handler saw %q", seen)
	}
}

// A body arrives as the stdin stream, and the handler reads it whole.
// This is what a save and an upload both depend on.
func TestFastCGIDeliversTheBody(t *testing.T) {
	var seen string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := make([]byte, r.ContentLength)
		io.ReadFull(r.Body, body)
		seen = string(body)
		w.Write([]byte("ok"))
	})
	body := []byte(`{"title":"A page"}`)
	askOverFastCGI(t, h, fcgiRequest{
		method: "POST",
		url:    "/api/pages",
		body:   body,
		params: map[string]string{
			"REQUEST_METHOD":  "POST",
			"SERVER_PROTOCOL": "HTTP/1.1",
			"HTTP_HOST":       "edit.example.com",
			"REQUEST_URI":     "/api/pages",
			"CONTENT_TYPE":    "application/json",
			// The length is what the proxy says the body is, and the
			// server reads exactly that much.  It is computed from
			// the body rather than written out, so the test cannot
			// lie about it.
			"CONTENT_LENGTH": fmt.Sprintf("%d", len(body)),
		},
	})
	if seen != string(body) {
		t.Errorf("the handler saw the body %q, want %q", seen, body)
	}
}

// The scheme comes from the proxy, so the redirect to the login page
// still builds an https:// address.  The proxy says so with
// HTTPS=on, which is what nginx sends for a request that came over
// TLS.
func TestFastCGIKnowsTheRequestWasOverTLS(t *testing.T) {
	var overTLS bool
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		overTLS = r.TLS != nil
		w.Write([]byte("ok"))
	})
	askOverFastCGI(t, h, fcgiRequest{
		method: "GET",
		url:    "/api/pages",
		params: map[string]string{
			"REQUEST_METHOD":  "GET",
			"SERVER_PROTOCOL": "HTTP/1.1",
			"HTTP_HOST":       "edit.example.com",
			"REQUEST_URI":     "/api/pages",
			"HTTPS":           "on",
		},
	})
	if !overTLS {
		t.Error("the handler did not see the request as being over TLS")
	}
}

// The answer carries the status and the headers, so the editor can
// tell a conflict from a refusal.
func TestFastCGICarriesTheStatusAndTheHeaders(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", "\"abc123\"")
		w.WriteHeader(http.StatusPreconditionFailed)
		w.Write([]byte(`{"error":"conflict"}`))
	})
	answer := askOverFastCGI(t, h, fcgiRequest{
		method: "PUT",
		url:    "/api/pages/hello",
		params: map[string]string{
			"REQUEST_METHOD":  "PUT",
			"SERVER_PROTOCOL": "HTTP/1.1",
			"HTTP_HOST":       "edit.example.com",
			"REQUEST_URI":     "/api/pages/hello",
		},
	})
	if answer.status != http.StatusPreconditionFailed {
		t.Errorf("the status is %d, want 412", answer.status)
	}
	// Go canonicalizes the header name, so it arrives as "Etag".
	if answer.headers["Etag"] != "\"abc123\"" {
		t.Errorf("the etag is %q", answer.headers["Etag"])
	}
	if !strings.Contains(answer.body, "conflict") {
		t.Errorf("the body is %q", answer.body)
	}
}

// askOverFastCGI starts the server on a socket, asks it something, and
// stops it.
func askOverFastCGI(t *testing.T, h http.Handler, req fcgiRequest) fcgiAnswer {
	t.Helper()
	dir := shortSocketDir(t)
	path := filepath.Join(dir, "fcgi.sock")
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() {
		stopped <- Run(ctx, path, h)
	}()
	waitForSocket(t, path)
	answer := do(t, path, req)
	cancel()
	select {
	case err := <-stopped:
		if err != nil {
			t.Errorf("the server stopped with an error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("the server did not stop")
	}
	return answer
}

// The server serves the same handler over both protocols, so a route
// that works over HTTP works over FastCGI.
func TestBothProtocolsServeTheSameRoutes(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/pages", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("the pages"))
	})
	dir := shortSocketDir(t)
	path := filepath.Join(dir, "both.sock")
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() {
		stopped <- Run(ctx, path, mux)
	}()
	waitForSocket(t, path)

	answer := do(t, path, fcgiRequest{
		method: "GET",
		url:    "/api/pages",
		params: map[string]string{
			"REQUEST_METHOD":  "GET",
			"SERVER_PROTOCOL": "HTTP/1.1",
			"HTTP_HOST":       "edit.example.com",
			"REQUEST_URI":     "/api/pages",
		},
	})
	if answer.status != 200 {
		t.Errorf("the status over FastCGI is %d", answer.status)
	}
	if !strings.Contains(answer.body, "the pages") {
		t.Errorf("the body over FastCGI is %q", answer.body)
	}

	// And the same route over HTTP, for the comparison.
	ts := httptest.NewServer(mux)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/api/pages")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("the status over HTTP is %d", resp.StatusCode)
	}

	cancel()
	<-stopped
}

// The socket is left behind when the server is killed, and the next
// start removes it.  This is the crash case, and it is why the
// listener checks for a stale socket.
func TestTheSocketIsLeftBehindAndThenRemoved(t *testing.T) {
	dir := shortSocketDir(t)
	path := filepath.Join(dir, "fcgi.sock")
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() {
		stopped <- Run(ctx, path, http.NotFoundHandler())
	}()
	waitForSocket(t, path)

	// The server is stopped, and a socket is left behind the way a
	// crash leaves one.
	cancel()
	<-stopped
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ul := l.(*net.UnixListener)
	ul.SetUnlinkOnClose(false)
	l.Close()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the socket was not left behind: %v", err)
	}

	// The next start removes it.
	l2, err := Listen(path)
	if err != nil {
		t.Fatalf("the server did not start over the stale socket: %v", err)
	}
	defer l2.Close()
}
