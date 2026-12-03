// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package serve

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sort"
	"strings"
	"testing"
	"time"
)

// The FastCGI client, so the FastCGI path can be tested without
// anything installed.
//
// The standard library has the responder but no client, and a test
// that needs a package installed is a test that does not run.  This is
// the protocol, in a hundred lines.
//
// Three things about it are easy to get wrong, and each of them cost a
// try when this was written:
//
//   - the role in BEGIN_REQUEST is a big-endian uint16, so the record
//     body starts {0, role, flags, ...} and not {role, 0, ...};
//   - a name-value pair puts BOTH lengths first, then the name, then
//     the value.  Interleaving them -- length, name, length, value --
//     is what a person would guess, and it does not parse;
//   - a record is padded to a multiple of eight bytes, and the padding
//     is part of the record.  A reader that does not skip it reads the
//     next record in the wrong place.

// fcgiRequest is one request to make over FastCGI.
type fcgiRequest struct {
	method string
	url    string
	// params are the FastCGI parameters, which is how the proxy's
	// headers arrive.
	params map[string]string
	body   []byte
}

// fcgiAnswer is what came back.
type fcgiAnswer struct {
	status  int
	headers map[string]string
	body    string
}

// do speaks FastCGI to the server on the socket and returns the answer.
func do(t *testing.T, path string, req fcgiRequest) fcgiAnswer {
	t.Helper()
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(30 * time.Second))

	// The whole request goes in one write.  The server may answer and
	// close the connection as soon as it has the parameters, before it
	// reads the body: a GET does not wait for it.  Written record by
	// record, the last records then meet a closed socket, and the write
	// fails with a broken pipe although the answer is already on its
	// way.  One write is in the socket before the server can close it.
	var request bytes.Buffer
	writeRecord(&request, fcgiBeginRequest, []byte{0, fcgiRoleResponder, 0, 0, 0, 0, 0, 0})
	for _, k := range sortedKeys(req.params) {
		writeRecord(&request, fcgiParams, nameValue(k, req.params[k]))
	}
	writeRecord(&request, fcgiParams, nil) // end of the parameters
	writeRecord(&request, fcgiStdin, req.body)
	writeRecord(&request, fcgiStdin, nil) // end of the body
	if _, err := c.Write(request.Bytes()); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	for {
		typ, content := readRecord(t, c)
		switch typ {
		case fcgiStdout:
			out.Write(content)
			if len(content) == 0 {
				return parseAnswer(out.String())
			}
		case fcgiStderr:
			if len(content) > 0 {
				t.Logf("the server said: %s", content)
			}
		case fcgiEndRequest:
			return parseAnswer(out.String())
		}
	}
}

// parseAnswer takes the answer apart.
//
// The answer is in the CGI form: a status line, the headers, a blank
// line, and then the body.
func parseAnswer(answer string) fcgiAnswer {
	head, body, _ := strings.Cut(answer, "\r\n\r\n")
	lines := strings.Split(head, "\r\n")
	a := fcgiAnswer{headers: map[string]string{}}
	if len(lines) > 0 {
		// "Status: 200 OK"
		if _, after, found := strings.Cut(lines[0], ": "); found {
			var code int
			fmt.Sscanf(after, "%d", &code)
			a.status = code
		}
	}
	for _, line := range lines[1:] {
		name, value, found := strings.Cut(line, ": ")
		if found {
			a.headers[name] = value
		}
	}
	a.body = body
	return a
}

// nameValue encodes one name-value pair.
//
// The protocol puts BOTH lengths first, then the name, then the value.
func nameValue(name, value string) []byte {
	b := []byte{}
	b = append(b, length(len(name))...)
	b = append(b, length(len(value))...)
	b = append(b, name...)
	b = append(b, value...)
	return b
}

// length encodes a length: one byte if it is under 128, otherwise four
// bytes big-endian with the top bit set.
func length(n int) []byte {
	if n < 128 {
		return []byte{byte(n)}
	}
	return []byte{
		byte(n>>24) | 0x80,
		byte(n >> 16),
		byte(n >> 8),
		byte(n),
	}
}

// The record types, from the FastCGI protocol.
const (
	fcgiBeginRequest = 1
	fcgiEndRequest   = 3
	fcgiParams       = 4
	fcgiStdin        = 5
	fcgiStdout       = 6
	fcgiStderr       = 7
)

// fcgiRoleResponder is the role the responder takes.
const fcgiRoleResponder = 1

// writeRecord adds one record to the request.
//
// The content is padded to a multiple of eight bytes, and the padding
// is part of the record.  A record holds at most 65535 bytes, which is
// more than any test sends.
func writeRecord(w *bytes.Buffer, typ byte, content []byte) {
	pad := (8 - len(content)%8) % 8
	w.Write([]byte{
		1, typ,
		0, 1, // the request id
		byte(len(content) >> 8), byte(len(content)),
		byte(pad),
		0, // reserved
	})
	w.Write(content)
	w.Write(make([]byte, pad))
}

// readRecord reads one record.
func readRecord(t *testing.T, c net.Conn) (byte, []byte) {
	t.Helper()
	head := make([]byte, 8)
	if _, err := io.ReadFull(c, head); err != nil {
		t.Fatalf("the record header could not be read: %v", err)
	}
	typ := head[1]
	size := int(binary.BigEndian.Uint16(head[4:6]))
	pad := int(head[6])
	content := make([]byte, size)
	if _, err := io.ReadFull(c, content); err != nil {
		t.Fatalf("the record could not be read: %v", err)
	}
	if pad > 0 {
		if _, err := io.ReadFull(c, make([]byte, pad)); err != nil {
			t.Fatalf("the padding could not be read: %v", err)
		}
	}
	return typ, content
}

// sortedKeys returns the keys of a map in order, so the parameters
// always go out the same way.
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
