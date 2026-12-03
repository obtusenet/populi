// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

// Package serve opens the listener the editor answers on.
//
// The server speaks one protocol at a time, and the address decides
// which: a TCP address (host and port) is an HTTP server, and a path
// that starts with a slash is a Unix socket answering FastCGI.  There
// is no second setting to disagree with the first.  Both protocols use
// the same handler, so the difference is the envelope around it, not
// the application.
package serve

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/fcgi"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Protocol is how the server speaks to the proxy in front of it.
//
// The address decides the protocol, so there is no way to configure
// one that disagrees with the socket that is opened.
type Protocol int

const (
	// ProtocolHTTP is the plain HTTP server.
	ProtocolHTTP Protocol = iota
	// ProtocolFastCGI is the FastCGI responder, for a proxy that
	// speaks FastCGI.
	ProtocolFastCGI
)

// ProtocolFor says which protocol an address is served with.
//
// A path that starts with a slash is a Unix socket, and a Unix socket
// is the FastCGI form; anything else is a TCP address, and the HTTP
// server.  The rule lives here so the configuration, the log and the
// listener cannot drift apart.
func ProtocolFor(addr string) Protocol {
	if IsUnixSocket(addr) {
		return ProtocolFastCGI
	}
	return ProtocolHTTP
}

// String names the protocol, for the log at startup.
func (p Protocol) String() string {
	switch p {
	case ProtocolFastCGI:
		return "FastCGI"
	default:
		return "HTTP"
	}
}

// socketMode is the mode the Unix socket is created with.
//
// A socket created with the default mode is readable by everybody, and
// the proxy in front of the editor is the only thing that should reach
// it.  0660 gives the owner and the group access and nobody else.
const socketMode = 0o660

// ErrInUse means something is already listening on the address.
var ErrInUse = errors.New("the address is in use")

// IsUnixSocket reports whether an address names a Unix socket.
//
// A path that starts with a slash is a socket; anything else is a TCP
// address.  The path must therefore be a full path: a relative one
// would be resolved against the working directory of whatever started
// the server, and the proxy would be looking for it somewhere else.
func IsUnixSocket(addr string) bool {
	return strings.HasPrefix(addr, "/")
}

// ValidateTCPAddress checks that an address is a host and a port.
//
// The message says what an address looks like, because the common
// mistake is a bare host name, and the answer to that is a port.
func ValidateTCPAddress(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%w: %v", errTCPAddress, err)
	}
	if host == "" {
		return fmt.Errorf("%w: no host in %q", errTCPAddress, addr)
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		return fmt.Errorf("%w: %q is not a port", errTCPAddress, port)
	}
	if n < 0 || n > 65535 {
		return fmt.Errorf("%w: %d is out of range", errTCPAddress, n)
	}
	return nil
}

// errTCPAddress says what a TCP address looks like, and what a socket
// path looks like, because the two are told apart by the first
// character and a bare name is the mistake that is easy to make.
var errTCPAddress = errors.New("a TCP address needs a host and a port, like 127.0.0.1:9000; a socket path starts with /")

// drainTimeout is how long a stop waits for the requests in flight.
// A save or a publish runs git and may rebuild the site; cutting one off
// half-way leaves the content repository between two states.
const drainTimeout = 30 * time.Second

// newHTTPServer is the HTTP server, with timeouts: a client that never
// sends its headers, or never finishes its body, must not hold a
// connection forever.  There is no write timeout, because a publish
// rebuilds the site before it answers, and that can take a while.
func newHTTPServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       2 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
}

// Run serves the handler on the address.
//
// It returns when the server stops, which is when the context is
// cancelled, and not before the requests in flight have been answered
// (for up to drainTimeout).  The address decides the protocol: a TCP
// address is the ordinary HTTP server, and a Unix socket is the FastCGI
// responder the standard library provides.  Both speak the same handler
// to the same proxy contract.
func Run(ctx context.Context, addr string, handler http.Handler) error {
	l, err := Listen(addr)
	if err != nil {
		return err
	}
	if ProtocolFor(addr) == ProtocolFastCGI {
		return runFastCGI(ctx, l, handler)
	}
	srv := newHTTPServer(handler)
	shut := make(chan error, 1)
	go func() {
		<-ctx.Done()
		dctx, cancel := context.WithTimeout(context.Background(), drainTimeout)
		defer cancel()
		shut <- srv.Shutdown(dctx)
	}()
	if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return <-shut
}

// runFastCGI serves FastCGI until the context is cancelled.  The
// standard library's responder has no shutdown of its own, so the
// listener is closed to stop it, and the requests in flight are counted
// and waited for.
func runFastCGI(ctx context.Context, l net.Listener, handler http.Handler) error {
	var flight inFlight
	counted := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flight.add(1)
		defer flight.add(-1)
		fastCGIIdentity(r)
		handler.ServeHTTP(w, r)
	})
	go func() {
		<-ctx.Done()
		l.Close()
	}()
	err := stopped(fcgi.Serve(l, counted))
	flight.wait(drainTimeout)
	return err
}

// fastCGIIdentity puts the web server's REMOTE_USER where the editor
// looks for the user's name, X-Forwarded-User.
//
// Over FastCGI the HTTP_* parameters are the client's own request
// headers: OpenBSD httpd passes every one of them on, and cannot set
// one of its own from the login.  So an X-Forwarded-User that arrives
// over FastCGI may have been written by the client, and it is dropped.
// REMOTE_USER is the web server's own record of who logged in (RFC
// 3875 §4.1.11), sent only when it authenticated the request; that is
// the name the editor is given.  With no REMOTE_USER there is no name,
// and the session cookie, when signet is configured, is all there is.
func fastCGIIdentity(r *http.Request) {
	r.Header.Del("X-Forwarded-User")
	if u := strings.TrimSpace(fcgi.ProcessEnv(r)["REMOTE_USER"]); u != "" {
		r.Header.Set("X-Forwarded-User", u)
	}
}

// inFlight counts the requests being answered.
type inFlight struct {
	mu sync.Mutex
	n  int
}

func (f *inFlight) add(d int) {
	f.mu.Lock()
	f.n += d
	f.mu.Unlock()
}

// wait returns when nothing is in flight, or when the timeout runs out.
func (f *inFlight) wait(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		n := f.n
		f.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// stopped turns the error a server returns when it is shut down into
// no error at all.
//
// The listener is closed to stop the server, and both of the servers
// report that as a failure to accept a connection.  It is not a
// failure: it is what was asked for.
func stopped(err error) error {
	if err == nil || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// Listen opens the listener for an address.
//
// A path that starts with a slash is a Unix socket; anything else is a
// TCP address.  A socket left behind by a crash is removed, because
// nothing is listening on it; a socket that IS in use is not, because
// taking it would take the address away from a server that is running.
func Listen(addr string) (net.Listener, error) {
	if addr == "" {
		return nil, errors.New("the address is empty")
	}
	if IsUnixSocket(addr) {
		return listenUnix(addr)
	}
	if err := ValidateTCPAddress(addr); err != nil {
		return nil, err
	}
	return net.Listen("tcp", addr)
}

// listenUnix opens the listener on a Unix socket.
func listenUnix(path string) (net.Listener, error) {
	if err := clearStaleSocket(path); err != nil {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// The mode is set after the socket is created, because that is the
	// only way to set it.  The window is the length of one call, and
	// the socket is not accepting anything yet.
	if err := os.Chmod(path, socketMode); err != nil {
		l.Close()
		return nil, fmt.Errorf("the socket mode could not be set: %w", err)
	}
	return l, nil
}

// clearStaleSocket removes a socket file that nothing is listening on.
//
// A file that is not a socket is not ours to remove, and a socket that
// something is listening on is not ours to take: it belongs to a server
// that is running.
func clearStaleSocket(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if st.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("%s exists and is not a socket", path)
	}
	// A socket that answers is in use.  One that refuses the connection
	// is what a crash leaves behind.
	if c, err := net.Dial("unix", path); err == nil {
		c.Close()
		return fmt.Errorf("%s: %w", path, ErrInUse)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("the socket left behind by a crash could not be removed: %w", err)
	}
	return nil
}
