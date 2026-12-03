// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package serve

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// blockingHandler answers once it is released, and says when a request
// has arrived.
func blockingHandler() (http.Handler, chan struct{}, chan struct{}) {
	arrived := make(chan struct{}, 1)
	release := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-release
		w.Write([]byte("done"))
	})
	return h, arrived, release
}

// A stop waits for the requests in flight: a save that is half-way
// through a commit is finished, not cut off.
func TestStopWaitsForARequestInFlightOverHTTP(t *testing.T) {
	addr := freeTCPAddress(t)
	h, arrived, release := blockingHandler()
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- Run(ctx, addr, h) }()

	answered := make(chan string, 1)
	go func() {
		resp, err := getWithRetry(t, "http://"+addr+"/api/pages/x")
		if err != nil {
			answered <- "error: " + err.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		answered <- string(b)
	}()
	<-arrived
	cancel()
	select {
	case <-stopped:
		t.Fatal("the server stopped with a request in flight")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if got := <-answered; got != "done" {
		t.Errorf("the request in flight got %q", got)
	}
	stop(t, stopped)
}

func TestStopWaitsForARequestInFlightOverFastCGI(t *testing.T) {
	path := filepath.Join(shortSocketDir(t), "fcgi.sock")
	h, arrived, release := blockingHandler()
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- Run(ctx, path, h) }()
	waitForSocket(t, path)

	answered := make(chan fcgiAnswer, 1)
	go func() {
		answered <- do(t, path, fcgiRequest{method: "GET", url: "/api/pages/x", params: map[string]string{
			"REQUEST_METHOD": "GET", "SERVER_PROTOCOL": "HTTP/1.1",
			"HTTP_HOST": "edit.example.com", "REQUEST_URI": "/api/pages/x",
		}})
	}()
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("the request never reached the handler")
	}
	cancel()
	select {
	case <-stopped:
		t.Fatal("the server stopped with a request in flight")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if got := <-answered; !strings.Contains(got.body, "done") {
		t.Errorf("the request in flight got %q", got.body)
	}
	stop(t, stopped)
}

// The HTTP server does not wait forever for a client that never sends
// its headers.
func TestTheHTTPServerHasTimeouts(t *testing.T) {
	srv := newHTTPServer(http.NotFoundHandler())
	if srv.ReadHeaderTimeout <= 0 || srv.IdleTimeout <= 0 || srv.ReadTimeout <= 0 {
		t.Errorf("timeouts: header %v, read %v, idle %v", srv.ReadHeaderTimeout, srv.ReadTimeout, srv.IdleTimeout)
	}
}
