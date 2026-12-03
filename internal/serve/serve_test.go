// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package serve

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run serves the handler on the address.
//
// It returns when the server stops.  The test starts it on a TCP
// address, speaks one request to it, and stops it.  A Unix socket
// would be the FastCGI form, so HTTP is tested on the address that
// means HTTP.
func TestRunServesOverHTTP(t *testing.T) {
	addr := freeTCPAddress(t)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("hello over " + r.URL.Path))
	})
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() {
		stopped <- Run(ctx, addr, h)
	}()
	resp, err := getWithRetry(t, "http://"+addr+"/api/pages")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "hello over /api/pages") {
		t.Errorf("the answer was %q", body)
	}
	cancel()
	stop(t, stopped)
}

// freeTCPAddress finds a port nothing is listening on, and returns it
// as an address Run can bind.  The listener is closed first, so there
// is a small window in which something else could take it; that is the
// ordinary way to ask the kernel for a port.
func freeTCPAddress(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

// getWithRetry waits for the server to accept connections, because it
// runs in a goroutine and is not listening the instant the test starts.
func getWithRetry(t *testing.T, url string) (*http.Response, error) {
	t.Helper()
	var last error
	for i := 0; i < 200; i++ {
		resp, err := http.Get(url)
		if err == nil {
			return resp, nil
		}
		last = err
		time.Sleep(10 * time.Millisecond)
	}
	return nil, last
}

// waitForSocket waits for the server to create its socket.
//
// The server runs in a goroutine, so the socket is not there the
// instant the test starts.  A dial that fails because the socket is
// not there yet says nothing about the server.
func waitForSocket(t *testing.T, path string) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the server did not create %s", path)
}

func TestListenTCP(t *testing.T) {
	l, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if l.Addr().Network() != "tcp" {
		t.Errorf("network = %q, want tcp", l.Addr().Network())
	}
}

// shortSocketDir makes a directory for a Unix socket.
//
// A Unix socket address is limited by sockaddr_un.sun_path: 104 bytes
// on OpenBSD, 108 on Linux.  t.TempDir() is not safe for this, because
// the OpenBSD port builds and tests under /usr/ports/pobj/..., which is
// longer than that; bind fails there with EINVAL.  /tmp is short on
// every platform scribe runs on, and the cleanup removes the socket,
// which is a file, so the directory goes as a whole.
func shortSocketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "scribe-sock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestListenUnixCreatesTheSocket(t *testing.T) {
	dir := shortSocketDir(t)
	path := filepath.Join(dir, "scribe.sock")
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the socket was not created: %v", err)
	}
}

// A socket created with the default mode is readable by everybody, and
// the proxy in front of the editor is the only thing that should reach
// it.  The mode is set before the listener is returned, so there is no
// window in which it is open.
func TestListenUnixSetsTheMode(t *testing.T) {
	dir := shortSocketDir(t)
	path := filepath.Join(dir, "scribe.sock")
	l, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := st.Mode().Perm(); perm != socketMode {
		t.Errorf("the socket mode is %04o, want %04o", perm, socketMode)
	}
}

// A socket left behind by a crash would stop the server from starting.
// It is removed, because nothing is listening on it.
func TestListenUnixRemovesAStaleSocket(t *testing.T) {
	dir := shortSocketDir(t)
	path := filepath.Join(dir, "scribe.sock")
	leave := staleSocket(t, path)

	l, err := Listen(path)
	if err != nil {
		t.Fatalf("a stale socket stopped the server from starting: %v", err)
	}
	defer l.Close()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the socket is missing after a stale one was removed: %v", err)
	}
	leave()
}

// A socket that something IS listening on must not be removed: that
// would take the address away from a server that is running.
func TestListenUnixRefusesToTakeALiveSocket(t *testing.T) {
	dir := shortSocketDir(t)
	path := filepath.Join(dir, "scribe.sock")
	live, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()

	if _, err := Listen(path); err == nil {
		t.Fatal("the server took a socket that was in use")
	}
}

// A file that is not a socket is not ours to remove.
func TestListenUnixRefusesARegularFile(t *testing.T) {
	dir := shortSocketDir(t)
	path := filepath.Join(dir, "notasocket")
	if err := os.WriteFile(path, []byte("some data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(path); err == nil {
		t.Fatal("the server took a regular file for its socket")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the file was removed: %v", err)
	}
}

// A path that is not absolute is refused: the server would create the
// socket against the working directory of whatever started it, and the
// proxy would be looking for it somewhere else entirely.
func TestListenRefusesARelativePath(t *testing.T) {
	if _, err := Listen("scribe.sock"); err == nil {
		t.Fatal("the server accepted a relative socket path")
	}
}

func TestListenRefusesAnEmptyAddress(t *testing.T) {
	if _, err := Listen(""); err == nil {
		t.Fatal("the server accepted an empty address")
	}
}

// Listen has to refuse a TCP address that is not a host and a port, and
// say what an address looks like while it does.  The standard library
// refuses these too, but its message says only "missing port in
// address", which does not tell an operator what to write.
func TestListenRefusesABadTCPAddress(t *testing.T) {
	for _, a := range []string{"not-an-address", "127.0.0.1", "127.0.0.1:99999"} {
		_, err := Listen(a)
		if err == nil {
			t.Errorf("Listen(%q) = nil, want an error", a)
			continue
		}
		if !strings.Contains(err.Error(), "127.0.0.1:9000") {
			t.Errorf("Listen(%q) = %v: the message does not say what an address looks like", a, err)
		}
	}
}

// The address says which kind of socket it is: a path that starts with
// / is a Unix socket, anything else is a TCP address.
func TestIsUnixSocket(t *testing.T) {
	cases := []struct {
		addr string
		want bool
	}{
		{"/var/run/scribe/fcgi.sock", true},
		{"/tmp/x.sock", true},
		{"127.0.0.1:9000", false},
		{"localhost:9000", false},
		{"scribe.sock", false},
		{"", false},
	}
	for _, c := range cases {
		if got := IsUnixSocket(c.addr); got != c.want {
			t.Errorf("IsUnixSocket(%q) = %v, want %v", c.addr, got, c.want)
		}
	}
}

// The address decides the protocol: a socket path answers FastCGI, and
// a TCP address answers HTTP.
func TestProtocolFor(t *testing.T) {
	cases := []struct {
		addr string
		want Protocol
	}{
		{"/var/run/scribe/fcgi.sock", ProtocolFastCGI},
		{"/tmp/x.sock", ProtocolFastCGI},
		{"127.0.0.1:8080", ProtocolHTTP},
		{"localhost:9000", ProtocolHTTP},
	}
	for _, c := range cases {
		if got := ProtocolFor(c.addr); got != c.want {
			t.Errorf("ProtocolFor(%q) = %v, want %v", c.addr, got, c.want)
		}
	}
}

// A TCP address that is not a host and a port is refused with a
// message that says what was expected.
func TestValidateTCPAddress(t *testing.T) {
	good := []string{"127.0.0.1:9000", "localhost:8080", "[::1]:9000", "0.0.0.0:1"}
	for _, a := range good {
		if err := ValidateTCPAddress(a); err != nil {
			t.Errorf("ValidateTCPAddress(%q) = %v, want nil", a, err)
		}
	}
	bad := []string{"not-an-address", "127.0.0.1", "127.0.0.1:99999", "127.0.0.1:notaport", "127.0.0.1:"}
	for _, a := range bad {
		err := ValidateTCPAddress(a)
		if err == nil {
			t.Errorf("ValidateTCPAddress(%q) = nil, want an error", a)
			continue
		}
		if !strings.Contains(err.Error(), "127.0.0.1:9000") {
			t.Errorf("ValidateTCPAddress(%q) = %v: the message does not say what an address looks like", a, err)
		}
	}
}

// The error for an address that names neither a socket nor a TCP
// address says which is which.
func TestValidateTCPAddressSaysWhatIsExpected(t *testing.T) {
	err := ValidateTCPAddress("scribe.sock")
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"/", "host and a port"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the message %q does not mention %q", err, want)
		}
	}
}

// staleSocket leaves a socket file behind the way a crash does: the
// listener is closed without unlinking it.
func staleSocket(t *testing.T, path string) func() {
	t.Helper()
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ul, ok := l.(*net.UnixListener)
	if !ok {
		t.Fatalf("the listener is a %T, not a UnixListener", l)
	}
	ul.SetUnlinkOnClose(false)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the socket was not left behind: %v", err)
	}
	return func() { os.Remove(path) }
}
