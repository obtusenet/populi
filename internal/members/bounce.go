// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"net/textproto"
	"regexp"
	"strings"
	"time"
)

// Bounces of the members' mail, sent by the system's mail service
// (populi(8), BOUNCES).  Each message goes out from
// local+<token>@domain (mail.bounces); the mail service hands what comes
// back to that address to "populi bounce", which reads it and
// records it against the message's member.
//
// A bounce is a delivery status notification (RFC 3464): a part of type
// message/delivery-status, in a multipart/report as the RFC has it, or in
// a multipart/mixed as OpenSMTPD sends it.  For each recipient it says
// an Action and a Status: failed with a 5.x.x status is a hard bounce,
// a 4.x.x status or a delay a soft one, and delivered, relayed or
// expanded is no bounce at all.  A spam complaint (RFC 5965,
// message/feedback-report) is a complaint.  A message that is none of
// these is kept as a soft bounce, so a mail service that writes its own
// kind of bounce still counts, but only after a few.

// tokenRe is a message's token.
var tokenRe = regexp.MustCompile(`^[0-9a-f]{24}$`)

// TokenOf answers the token of a bounce address, local+token@domain, and
// false for an address that has none.
func TokenOf(rcpt string) (string, bool) {
	rcpt = strings.Trim(strings.TrimSpace(rcpt), "<>")
	local, _, ok := strings.Cut(rcpt, "@")
	if !ok {
		return "", false
	}
	_, token, ok := strings.Cut(local, "+")
	token = strings.ToLower(token)
	return token, ok && tokenRe.MatchString(token)
}

// BounceReport is what a bounce says.
type BounceReport struct {
	// Kind is BounceHard, BounceSoft or BounceComplaint; "" for a
	// notice that is no failure (delivered, relayed).
	Kind string
	// Detail is the status and the diagnostic, for the administrator.
	Detail string
	// ID is the bounce's own Message-ID, or a hash of it, so one
	// delivered twice counts once.
	ID string
}

// maxBounce is the most of a bounce that is read.
const maxBounce = 1 << 20

// ParseBounce reads a bounce message.
func ParseBounce(r io.Reader) (BounceReport, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxBounce))
	if err != nil {
		return BounceReport{}, err
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return BounceReport{Kind: BounceSoft, Detail: "not a mail message", ID: hashID(raw)}, nil
	}
	rep := BounceReport{ID: strings.Trim(msg.Header.Get("Message-Id"), "<> ")}
	if rep.ID == "" {
		rep.ID = hashID(raw)
	}
	kind, detail, found := scanPart(textproto.MIMEHeader(msg.Header), msg.Body, 0)
	if !found {
		rep.Kind = BounceSoft
		rep.Detail = "a bounce with no delivery status: " + oneLineOf(msg.Header.Get("Subject"))
		return rep, nil
	}
	rep.Kind, rep.Detail = kind, detail
	return rep, nil
}

func hashID(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:16])
}

// scanPart looks through a part (and the parts in it) for a delivery
// status or a feedback report.
func scanPart(h textproto.MIMEHeader, body io.Reader, depth int) (kind, detail string, found bool) {
	if depth > 5 {
		return "", "", false
	}
	mt, params, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil {
		return "", "", false
	}
	switch {
	case mt == "message/delivery-status":
		k, d := readDeliveryStatus(body)
		return k, d, true
	case mt == "message/feedback-report":
		return BounceComplaint, "a spam complaint" + feedbackType(body), true
	case strings.HasPrefix(mt, "multipart/"):
		mr := multipart.NewReader(body, params["boundary"])
		for {
			p, err := mr.NextPart()
			if err != nil {
				return "", "", false
			}
			if k, d, ok := scanPart(p.Header, p, depth+1); ok {
				return k, d, true
			}
		}
	}
	return "", "", false
}

// readDeliveryStatus reads a message/delivery-status: the
// per-message fields, then a group of fields for each recipient.  The
// worst of the recipients is what the bounce says (a message here has
// one).
func readDeliveryStatus(body io.Reader) (string, string) {
	kind, detail := "", ""
	r := textproto.NewReader(bufio.NewReader(io.LimitReader(body, maxBounce)))
	for {
		h, err := r.ReadMIMEHeader()
		if len(h) > 0 && h.Get("Action") != "" {
			k, d := classify(h)
			if rank(k) > rank(kind) || detail == "" {
				kind, detail = k, d
			}
		}
		if err != nil {
			break
		}
	}
	if kind == "" && detail == "" {
		detail = "a delivery status with no failure in it"
	}
	return kind, detail
}

// classify says what one recipient's status is.
func classify(h textproto.MIMEHeader) (string, string) {
	action := strings.ToLower(strings.TrimSpace(h.Get("Action")))
	status := strings.TrimSpace(h.Get("Status"))
	detail := strings.TrimSpace(action + " " + status)
	if d := oneLineOf(h.Get("Diagnostic-Code")); d != "" {
		detail += ": " + d
	}
	switch {
	case action == "failed" && strings.HasPrefix(status, "5"):
		return BounceHard, detail
	case action == "failed" || action == "delayed" || strings.HasPrefix(status, "4"):
		return BounceSoft, detail
	}
	// delivered, relayed, expanded: no bounce.
	return "", detail
}

// rank orders the kinds: a hard bounce says more than a soft one.
func rank(kind string) int {
	switch kind {
	case BounceHard:
		return 2
	case BounceSoft:
		return 1
	}
	return 0
}

func feedbackType(body io.Reader) string {
	h, _ := textproto.NewReader(bufio.NewReader(io.LimitReader(body, 64<<10))).ReadMIMEHeader()
	if t := oneLineOf(h.Get("Feedback-Type")); t != "" {
		return " (" + t + ")"
	}
	return ""
}

// oneLineOf is a header value on one line, not too long to show.
func oneLineOf(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

// ErrNotABounceAddress is a recipient with no token, or a token no
// message of the queue has.
var ErrNotABounceAddress = errors.New("members: not the bounce address of a message sent")

// HandleBounce records the bounce msg, sent to rcpt, against the member
// of the message whose token rcpt carries.  It answers what the bounce
// said and the address's state after ("" when the bounce was no
// failure).
func HandleBounce(ctx context.Context, store *Store, rcpt string, msg io.Reader, now time.Time) (BounceReport, string, error) {
	token, ok := TokenOf(rcpt)
	if !ok {
		return BounceReport{}, "", ErrNotABounceAddress
	}
	id, email, err := store.ByToken(ctx, token)
	if errors.Is(err, ErrNoMember) {
		return BounceReport{}, "", ErrNotABounceAddress
	}
	if err != nil {
		return BounceReport{}, "", err
	}
	rep, err := ParseBounce(msg)
	if err != nil {
		return rep, "", fmt.Errorf("members: reading the bounce: %w", err)
	}
	if rep.Kind == "" {
		return rep, "", nil
	}
	state, err := store.Bounce(ctx, email, rep.Kind, "local", rep.Detail, "local:"+rep.ID, id, now)
	return rep, state, err
}
