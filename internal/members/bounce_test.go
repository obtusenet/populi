// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openBounce(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "bounces", name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// What each kind of bounce says.
func TestParseBounce(t *testing.T) {
	for _, c := range []struct {
		file, kind, detail, id string
	}{
		{"opensmtpd-failed.eml", BounceHard, "failed 5.0.0", "e0ac3830b92a6305@mail.example.org"},
		{"rfc3464-hard.eml", BounceHard, "failed 5.1.1: smtp; 550 5.1.1 <reader@example.net>: Recipient address rejected", "hard1@relay.example.net"},
		{"rfc3464-delayed.eml", BounceSoft, "delayed 4.4.1: smtp; 421 4.4.1 Connection timed out", "delay1@relay.example.net"},
		{"rfc3464-delivered.eml", "", "delivered 2.0.0", "ok1@relay.example.net"},
		{"arf-complaint.eml", BounceComplaint, "a spam complaint (abuse)", "arf1@isp.example.net"},
		{"plain.eml", BounceSoft, "a bounce with no delivery status: Undeliverable: Harbour notes", "sha256:"},
	} {
		rep, err := ParseBounce(openBounce(t, c.file))
		if err != nil {
			t.Errorf("%s: %v", c.file, err)
			continue
		}
		if rep.Kind != c.kind || !strings.HasPrefix(rep.Detail, c.detail) || !strings.HasPrefix(rep.ID, c.id) {
			t.Errorf("%s: %+v, want %s %q %s", c.file, rep, c.kind, c.detail, c.id)
		}
	}
	if rep, err := ParseBounce(strings.NewReader("not a message at all")); err != nil || rep.Kind != BounceSoft {
		t.Errorf("garbage: %+v %v", rep, err)
	}
}

func TestTokenOf(t *testing.T) {
	for in, want := range map[string]string{
		"bounce+0123456789abcdef01234567@mail.example.org":   "0123456789abcdef01234567",
		"<bounce+0123456789ABCDEF01234567@mail.example.org>": "0123456789abcdef01234567",
		"bounce@mail.example.org":                            "",
		"bounce+short@mail.example.org":                      "",
		"bounce+0123456789abcdef01234567":                    "",
		"bounce+0123456789abcdef0123456z@mail.example.org":   "",
	} {
		got, ok := TokenOf(in)
		if got != want && ok || ok != (want != "") {
			t.Errorf("TokenOf(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
}

// A bounce handed over for a message sent is recorded against its
// member; the same bounce twice counts once; one for no message is not
// recorded; a success notice is no bounce.
func TestHandleBounce(t *testing.T) {
	h, _ := mailSite(t)
	s := h.svc.Store
	ctx := context.Background()
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	list, _ := s.Recipients(ctx, []string{"vip"}, termsV1)
	if _, err := s.Enqueue(ctx, "gold:1", Published{Slug: "gold"}, list, now); err != nil {
		t.Fatal(err)
	}
	var token string
	s.db.QueryRow(`SELECT token FROM mail_queue WHERE email = 'vip@example.com'`).Scan(&token)
	rcpt := "bounce+" + token + "@mail.example.org"

	// A delay first: soft, the address still works.
	rep, state, err := HandleBounce(ctx, s, rcpt, openBounce(t, "rfc3464-delayed.eml"), now)
	if err != nil || rep.Kind != BounceSoft || state != MailOK {
		t.Errorf("a delay: %+v %q %v", rep, state, err)
	}
	// A success notice: nothing recorded.
	if rep, state, err := HandleBounce(ctx, s, rcpt, openBounce(t, "rfc3464-delivered.eml"), now); err != nil || rep.Kind != "" || state != "" {
		t.Errorf("a success: %+v %q %v", rep, state, err)
	}
	// The real OpenSMTPD bounce: hard, the address bounced.
	rep, state, err = HandleBounce(ctx, s, rcpt, openBounce(t, "opensmtpd-failed.eml"), now)
	if err != nil || rep.Kind != BounceHard || state != MailBounced {
		t.Errorf("a failure: %+v %q %v", rep, state, err)
	}
	// Handed over twice: one row.
	HandleBounce(ctx, s, rcpt, openBounce(t, "opensmtpd-failed.eml"), now)
	var n int
	s.db.QueryRow(`SELECT count(*) FROM mail_bounces WHERE email = 'vip@example.com'`).Scan(&n)
	if n != 2 {
		t.Errorf("%d bounces kept, want 2 (the delay and the failure)", n)
	}
	var qid int64
	var detail string
	s.db.QueryRow(`SELECT queue_id, detail FROM mail_bounces WHERE kind = 'hard'`).Scan(&qid, &detail)
	if qid == 0 || detail != "failed 5.0.0" {
		t.Errorf("the bounce's queue id %d, detail %q", qid, detail)
	}
	// No such message, or no token at all.
	for _, r := range []string{"bounce+ffffffffffffffffffffffff@mail.example.org", "bounce@mail.example.org", "someone@x.test"} {
		if _, _, err := HandleBounce(ctx, s, r, openBounce(t, "opensmtpd-failed.eml"), now); err != ErrNotABounceAddress {
			t.Errorf("%s: %v", r, err)
		}
	}
}
