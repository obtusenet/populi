// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// tempSendmail is a sendmail that keeps each message as fakeSendmail
// does, and answers EX_TEMPFAIL (75) for a recipient starting "later".
func tempSendmail(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	prog := filepath.Join(t.TempDir(), "sendmail")
	script := "#!/bin/sh\n" +
		"for a; do to=$a; done\n" +
		"case $to in later*) echo 'try again' >&2; exit 75 ;; fail*) echo 'no such user' >&2; exit 1 ;; esac\n" +
		"printf '%s\\n' \"$*\" > '" + dir + "'/\"$to.args\"\n" +
		"cat > '" + dir + "'/\"$to\"\n"
	if err := os.WriteFile(prog, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return prog, dir
}

func queueState(t *testing.T, s *Store, email string) (state string, attempts int, next string) {
	t.Helper()
	if err := s.db.QueryRow(`SELECT state, attempts, next_at FROM mail_queue WHERE email = ? ORDER BY id DESC LIMIT 1`, email).
		Scan(&state, &attempts, &next); err != nil {
		t.Fatal(err)
	}
	return
}

// A failure that may pass is sent again later, on the schedule, and
// given up after a day; a failure for good is not sent again.
func TestQueueRetries(t *testing.T) {
	h, site := mailSite(t)
	ctx := context.Background()
	if _, err := h.svc.Store.Create(ctx, Member{Email: "later@example.com", Level: "vip", MailPosts: true,
		LicenseVersion: termsV1, LicenseAnswer: LicenseAccepted}, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.svc.Store.SetGrant(ctx, "later@example.com", "vip", "admin@example.com", time.Now())
	prog, dir := tempSendmail(t)
	cfg := Mail{From: "news@site.test", Sendmail: prog}
	prov := sendmailFor(t, cfg)
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	d := MailPublished(ctx, h.svc.Store, h.content, site, cfg, prov, GraceOf(nil), "gold:1",
		Published{Slug: "gold", Title: "Gold", Reach: []string{"vip"}}, t0)
	if d.Sent != 1 || d.Retrying != 1 || d.Failed != 1 {
		t.Fatalf("first run: %+v", d)
	}
	if st, n, next := queueState(t, h.svc.Store, "later@example.com"); st != "queued" || n != 1 || next != stamp(t0.Add(time.Minute)) {
		t.Errorf("later@: %s %d %s", st, n, next)
	}
	// Not due yet: nothing is sent.
	if d := Deliver(ctx, h.svc.Store, site, cfg, prov, t0.Add(30*time.Second)); d.Sent+d.Retrying+d.Failed != 0 {
		t.Errorf("before its time: %+v", d)
	}
	// Due: tried again, and again later.
	if d := Deliver(ctx, h.svc.Store, site, cfg, prov, t0.Add(time.Minute)); d.Retrying != 1 {
		t.Errorf("at its time: %+v", d)
	}
	if st, n, next := queueState(t, h.svc.Store, "later@example.com"); st != "queued" || n != 2 || next != stamp(t0.Add(6*time.Minute)) {
		t.Errorf("later@ again: %s %d %s", st, n, next)
	}
	// After a day it is given up.
	if d := Deliver(ctx, h.svc.Store, site, cfg, prov, t0.Add(25*time.Hour)); d.Failed != 1 {
		t.Errorf("after a day: %+v", d)
	}
	if st, _, _ := queueState(t, h.svc.Store, "later@example.com"); st != "failed" {
		t.Errorf("later@ at the end: %s", st)
	}
	// The one that failed for good was never tried again.
	if st, n, _ := queueState(t, h.svc.Store, "fail@example.com"); st != "failed" || n != 1 {
		t.Errorf("fail@: %s %d", st, n)
	}
	if got := strings.Join(sent(t, dir), " "); got != "vip@example.com" {
		t.Errorf("sent to %q", got)
	}
	msgs, err := h.svc.Store.Messages(ctx, 10)
	if err != nil || len(msgs) != 3 || msgs[0].Title != "Gold" || msgs[0].Provider != "sendmail" {
		t.Errorf("Messages: %+v %v", msgs, err)
	}
}

// A member who stops getting mail between the queue and the sending is
// not sent it.
func TestQueueMemberGone(t *testing.T) {
	h, site := mailSite(t)
	ctx := context.Background()
	prog, dir := fakeSendmail(t)
	cfg := Mail{From: "news@site.test", Sendmail: prog}
	prov := sendmailFor(t, cfg)
	now := time.Now()
	list, _ := h.svc.Store.Recipients(ctx, []string{"basic", "vip"}, termsV1)
	if _, err := h.svc.Store.Enqueue(ctx, "club:1", Published{Slug: "club"}, list, now); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.Store.SetMail(ctx, "basic@example.com", false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Store.Bounce(ctx, "vip@example.com", BounceHard, "test", "", "", 0, now); err != nil {
		t.Fatal(err)
	}
	d := Deliver(ctx, h.svc.Store, site, cfg, prov, now)
	if len(sent(t, dir)) != 0 || d.Sent != 0 {
		t.Errorf("sent to %v: %+v", sent(t, dir), d)
	}
	for _, e := range d.Errors {
		if !strings.Contains(e.Error(), "no longer gets mail") && !strings.Contains(e.Error(), "fail@") {
			t.Errorf("error: %v", e)
		}
	}
}

// With mail.bounces, each message is sent from its own bounce address,
// local+token@domain.
func TestQueueBounceAddress(t *testing.T) {
	h, site := mailSite(t)
	ctx := context.Background()
	prog, dir := fakeSendmail(t)
	cfg := Mail{From: "Harbour <news@site.test>", Sendmail: prog, Bounces: "bounce@mail.site.test"}
	MailPublished(ctx, h.svc.Store, h.content, site, cfg, sendmailFor(t, cfg), GraceOf(nil), "gold:1",
		Published{Slug: "gold", Reach: []string{"vip"}}, time.Now())
	args, _ := os.ReadFile(filepath.Join(dir, "vip@example.com.args"))
	var token string
	h.svc.Store.db.QueryRow(`SELECT token FROM mail_queue WHERE email = 'vip@example.com'`).Scan(&token)
	if want := "-i -f bounce+" + token + "@mail.site.test -- vip@example.com"; strings.TrimSpace(string(args)) != want || len(token) != 24 {
		t.Errorf("sendmail was run with %q, want %q", args, want)
	}
	id, email, err := h.svc.Store.ByToken(ctx, token)
	if err != nil || email != "vip@example.com" || id == 0 {
		t.Errorf("ByToken: %d %q %v", id, email, err)
	}
	if _, _, err := h.svc.Store.ByToken(ctx, "nope"); err != ErrNoMember {
		t.Errorf("an unknown token: %v", err)
	}
}

// The bounce policy: a hard bounce, or three soft ones in thirty days,
// stops the mail; a complaint too; the same event counts once; turning
// mail on again clears it.
func TestBouncePolicy(t *testing.T) {
	h, _ := mailSite(t)
	s := h.svc.Store
	ctx := context.Background()
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	state := func(email string) string {
		m, err := s.Get(ctx, email)
		if err != nil {
			t.Fatal(err)
		}
		return m.MailState
	}
	if st, _ := s.Bounce(ctx, "basic@example.com", BounceHard, "local", "550 no such user", "ev1", 0, t0); st != MailBounced {
		t.Errorf("a hard bounce: %s", st)
	}
	// Soft: two in the window are not enough; an old one does not count.
	s.Bounce(ctx, "vip@example.com", BounceSoft, "local", "", "s0", 0, t0.Add(-40*24*time.Hour))
	s.Bounce(ctx, "vip@example.com", BounceSoft, "local", "", "s1", 0, t0)
	s.Bounce(ctx, "vip@example.com", BounceSoft, "local", "", "s1", 0, t0) // the same event
	if st, _ := s.Bounce(ctx, "vip@example.com", BounceSoft, "local", "", "s2", 0, t0); st != MailOK {
		t.Errorf("two soft bounces: %s", st)
	}
	if st, _ := s.Bounce(ctx, "vip@example.com", BounceSoft, "local", "", "s3", 0, t0); st != MailBounced {
		t.Errorf("three soft bounces: %s", st)
	}
	if st, _ := s.Bounce(ctx, "oldterms@example.com", BounceComplaint, "mailgun", "", "c1", 0, t0); st != MailComplained {
		t.Errorf("a complaint: %s", st)
	}
	list, _ := s.Recipients(ctx, nil, "")
	for _, m := range list {
		if m.Email != "fail@example.com" {
			t.Errorf("%s is still mailed", m.Email)
		}
	}
	// The member turns mail on again: it works again.
	if err := s.SetMail(ctx, "basic@example.com", true); err != nil {
		t.Fatal(err)
	}
	if st := state("basic@example.com"); st != MailOK {
		t.Errorf("mail on again: %s", st)
	}
	// A bounce for an address that is no member is kept, and changes
	// nobody.
	if st, err := s.Bounce(ctx, "stranger@example.com", BounceHard, "local", "", "", 0, t0); err != nil || st != "" {
		t.Errorf("a stranger: %q %v", st, err)
	}
}

// A database of schema 1 (0.26.0 to 0.28.0) is brought to 2, its
// members kept, with mail that works.
func TestMigrateFrom1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db", "members.db")
	if err := checkDir(path); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schema + `INSERT INTO members_schema (version) VALUES (1);
		INSERT INTO members (email, level, created_at, mail_posts, unsubscribe_key)
		VALUES ('old@example.com', 'basic', '2026-11-01T00:00:00Z', 1, 'k1');`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v int
	s.db.QueryRow(`SELECT version FROM members_schema`).Scan(&v)
	m, err := s.Get(context.Background(), "old@example.com")
	if v != schemaVersion || err != nil || m.MailState != MailOK || !m.MailPosts {
		t.Errorf("version %d, member %+v, %v", v, m, err)
	}
	if list, _ := s.Recipients(context.Background(), nil, ""); len(list) != 1 {
		t.Errorf("recipients: %v", list)
	}
}

// A message whose sender stopped half way is taken back after a while,
// and not before.
func TestQueueClaimTakenBack(t *testing.T) {
	h, _ := mailSite(t)
	s := h.svc.Store
	ctx := context.Background()
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	list, _ := s.Recipients(ctx, []string{"vip"}, termsV1)
	s.Enqueue(ctx, "gold:1", Published{Slug: "gold"}, list, t0)
	if got, _ := s.Claim(ctx, t0, 10); len(got) != 2 {
		t.Fatalf("claimed %d", len(got))
	}
	if got, _ := s.Claim(ctx, t0.Add(time.Minute), 10); len(got) != 0 {
		t.Errorf("claimed again at once: %d", len(got))
	}
	if got, _ := s.Claim(ctx, t0.Add(claimFor+time.Second), 10); len(got) != 2 {
		t.Errorf("not taken back: %d", len(got))
	}
}

// The mail section's settings.
func TestMailConfig(t *testing.T) {
	for _, c := range []struct {
		m    Mail
		want string
	}{
		{Mail{From: "a@x.test"}, ""},
		{Mail{From: "a@x.test", Provider: "sendmail", Bounces: "b@x.test"}, ""},
		{Mail{From: "a@x.test", Provider: "pigeon"}, `mail.provider: "pigeon" is not one of`},
		{Mail{From: "a@x.test", Bounces: "b+c@x.test"}, "no + in it"},
		{Mail{From: "a@x.test", Bounces: "Bounces <b@x.test>"}, "local@domain"},
		{Mail{From: "a@x.test", Bounces: "nodomain"}, "local@domain"},
		{Mail{From: "not an address"}, "mail.from"},
	} {
		err := c.m.check()
		if (c.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.m, err, c.want)
		}
	}
	if env, _ := (Mail{From: "News <n@x.test>"}).Envelope("t1"); env != "n@x.test" {
		t.Errorf("Envelope without bounces: %q", env)
	}
}
