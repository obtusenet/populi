// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"context"
	"mime"
	"net/mail"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// fakeSendmail is a sendmail that keeps each message in dir, named after
// its recipient, with its arguments; nothing leaves the machine.  A
// recipient starting "fail" is refused.
func fakeSendmail(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	prog := filepath.Join(t.TempDir(), "sendmail")
	script := "#!/bin/sh\n" +
		"for a; do to=$a; done\n" +
		"case $to in fail*) echo 'no such user' >&2; exit 1 ;; esac\n" +
		"printf '%s\\n' \"$*\" > '" + dir + "'/\"$to.args\"\n" +
		"cat > '" + dir + "'/\"$to\"\n"
	if err := os.WriteFile(prog, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return prog, dir
}

// mailSite is the harness's site, with members of each kind.
func mailSite(t *testing.T) (*harness, Site) {
	t.Helper()
	h := newHarness(t)
	ctx := context.Background()
	now := time.Now()
	add := func(email, name, level string, mailOn bool, license string) {
		m := Member{Email: email, Name: name, Level: level, MailPosts: mailOn}
		if license != "" {
			m.LicenseVersion, m.LicenseAnswer = license, LicenseAccepted
		}
		if _, err := h.svc.Store.Create(ctx, m, now); err != nil {
			t.Fatal(err)
		}
		// vip is paid: these members have it from the administrator.
		if level == "vip" {
			h.svc.Store.SetGrant(ctx, email, "vip", "admin@example.com", now)
		}
	}
	add("basic@example.com", "Bea Basic", "basic", true, termsV1)
	add("vip@example.com", "Vic Vip", "vip", true, termsV1)
	add("quiet@example.com", "Quentin", "basic", false, termsV1)
	add("oldterms@example.com", "Olga", "basic", true, "2020-01-01T00:00:00Z")
	add("leaving@example.com", "Lea", "vip", true, termsV1)
	if err := h.svc.Store.RequestDelete(ctx, "leaving@example.com", now); err != nil {
		t.Fatal(err)
	}
	// Mail on again behind the service's back: the state alone must
	// keep them off the list.
	if _, err := h.svc.Store.db.Exec(`UPDATE members SET mail_posts = 1 WHERE email = 'leaving@example.com'`); err != nil {
		t.Fatal(err)
	}
	add("fail@example.com", "Fay", "vip", true, termsV1)
	site, err := LoadSite(h.content)
	if err != nil {
		t.Fatal(err)
	}
	return h, site
}

func sent(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".args") {
			out = append(out, f.Name())
		}
	}
	sort.Strings(out)
	return out
}

// sendmailFor is the sendmail provider of a configuration.
func sendmailFor(t *testing.T, cfg Mail) Provider {
	t.Helper()
	p, err := NewProvider(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Who gets mail: active members with mail on who have accepted the
// license as it is, of the levels that can read the page.
func TestMailPublishedRecipients(t *testing.T) {
	h, site := mailSite(t)
	prog, dir := fakeSendmail(t)
	cfg := Mail{From: "Harbour Notes <news@site.test>", Sendmail: prog}
	prov := sendmailFor(t, cfg)
	ctx := context.Background()

	// A page for vip: vip members only.
	d := MailPublished(ctx, h.svc.Store, h.content, site, cfg, prov, GraceOf(nil), "gold:1",
		Published{Slug: "gold", Title: "Gold", URL: "https://site.test/members/gold.html", Reach: []string{"vip"}}, time.Now())
	if got := strings.Join(sent(t, dir), " "); got != "vip@example.com" || d.Sent != 1 || d.Queued != 2 || d.Failed != 1 {
		t.Errorf("a vip page went to %q (%+v)", got, d)
	}
	if len(d.Errors) != 1 || !strings.Contains(d.Errors[0].Error(), "fail@example.com") || !strings.Contains(d.Errors[0].Error(), "no such user") {
		t.Errorf("errors: %v", d.Errors)
	}
	// The same publish again (a hook run twice): nothing more.
	os.RemoveAll(dir)
	os.Mkdir(dir, 0o755)
	if d := MailPublished(ctx, h.svc.Store, h.content, site, cfg, prov, GraceOf(nil), "gold:1",
		Published{Slug: "gold", Title: "Gold", Reach: []string{"vip"}}, time.Now()); d.Queued != 0 || d.Sent != 0 || len(sent(t, dir)) != 0 {
		t.Errorf("a publish mailed twice: %+v", d)
	}

	// A page for basic reaches basic and vip.
	os.RemoveAll(dir)
	os.Mkdir(dir, 0o755)
	MailPublished(ctx, h.svc.Store, h.content, site, cfg, prov, GraceOf(nil), "club:1",
		Published{Slug: "club", Title: "Club", Reach: []string{"basic", "vip"}}, time.Now())
	if got := strings.Join(sent(t, dir), " "); got != "basic@example.com vip@example.com" {
		t.Errorf("a basic page went to %q", got)
	}

	// A public page: every member with mail on.
	os.RemoveAll(dir)
	os.Mkdir(dir, 0o755)
	MailPublished(ctx, h.svc.Store, h.content, site, cfg, prov, GraceOf(nil), "hello:1", Published{Slug: "hello", Title: "Hello"}, time.Now())
	if got := strings.Join(sent(t, dir), " "); got != "basic@example.com vip@example.com" {
		t.Errorf("a public page went to %q", got)
	}

	// No sender: nobody, and it says why.
	if d := MailPublished(ctx, h.svc.Store, h.content, site, Mail{Sendmail: prog}, prov, GraceOf(nil), "x:1", Published{Slug: "x"}, time.Now()); d.Sent != 0 || len(d.Errors) != 1 || !strings.Contains(d.Errors[0].Error(), "mail.from") {
		t.Errorf("no from: %+v", d)
	}
	// Membership off: nobody.
	off := site
	off.Membership = nil
	if d := MailPublished(ctx, h.svc.Store, h.content, off, cfg, prov, GraceOf(nil), "x:2", Published{Slug: "x"}, time.Now()); d.Sent != 0 || d.Errors != nil {
		t.Errorf("membership off: %+v", d)
	}
}

// The message: one recipient, the title encoded, the unsubscribe link
// in the text and in the RFC 8058 headers, the envelope sender given.
func TestMailMessage(t *testing.T) {
	h, site := mailSite(t)
	prog, dir := fakeSendmail(t)
	cfg := Mail{From: "Harbour Notes <news@site.test>", Sendmail: prog}
	MailPublished(context.Background(), h.svc.Store, h.content, site, cfg, sendmailFor(t, cfg), GraceOf(nil), "gold:1",
		Published{Slug: "gold", Title: "Café notes — gold", Description: "What we found.",
			URL: "https://site.test/members/gold.html", Reach: []string{"vip"}}, time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	raw, err := os.ReadFile(filepath.Join(dir, "vip@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("not a message: %v\n%s", err, raw)
	}
	m, _ := h.svc.Store.Get(context.Background(), "vip@example.com")
	unsub := "https://site.test/membership/unsubscribe?key=" + m.UnsubscribeKey
	subject, _ := new(mimeDecoder).DecodeHeader(msg.Header.Get("Subject"))
	for k, want := range map[string]string{
		"From":                  `"Harbour Notes" <news@site.test>`,
		"To":                    `"Vic Vip" <vip@example.com>`,
		"List-Unsubscribe":      "<" + unsub + ">",
		"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
		"Content-Type":          "text/plain; charset=utf-8",
		"Date":                  "Tue, 01 Dec 2026 09:00:00 +0000",
	} {
		if got := msg.Header.Get(k); got != want {
			t.Errorf("%s: %q, want %q", k, got, want)
		}
	}
	if id := msg.Header.Get("Message-ID"); !strings.HasPrefix(id, "<") || !strings.HasSuffix(id, "@site.test>") || len(id) != len("<@site.test>")+24 {
		t.Errorf("Message-ID %q", id)
	}
	if subject != "Café notes — gold" || !strings.HasPrefix(msg.Header.Get("Subject"), "=?utf-8?q?") {
		t.Errorf("Subject %q decodes to %q", msg.Header.Get("Subject"), subject)
	}
	body := string(raw[strings.Index(string(raw), "\r\n\r\n")+4:])
	for _, want := range []string{"Hello Vic Vip,", "Café notes — gold", "What we found.", "https://site.test/members/gold.html", unsub} {
		if !strings.Contains(body, want) {
			t.Errorf("the body lacks %q:\n%s", want, body)
		}
	}
	args, _ := os.ReadFile(filepath.Join(dir, "vip@example.com.args"))
	if strings.TrimSpace(string(args)) != "-i -f news@site.test -- vip@example.com" {
		t.Errorf("sendmail was run with %q", args)
	}
	// The link in the mail works: it is the unsubscribe page.
	res := h.req("GET", strings.TrimPrefix(unsub, "https://site.test"), "", nil, nil)
	if res.StatusCode != 200 || !strings.Contains(readAll(res), "Stop the mail") {
		t.Errorf("the mail's link: %d", res.StatusCode)
	}
}

// A title that would start another header is refused, not sent.
func TestMailRefusesALineBreak(t *testing.T) {
	_, site := mailSite(t)
	_, err := Compose(site, "news@site.test", Member{Email: "a@x.test", UnsubscribeKey: "k"},
		Published{Slug: "x", Title: "Hi\r\nBcc: everyone@x.test"}, time.Now(), "")
	if err == nil || !strings.Contains(err.Error(), "line break") {
		t.Errorf("Compose: %v", err)
	}
	if _, err := Compose(site, "not an address", Member{Email: "a@x.test"}, Published{Slug: "x"}, time.Now(), ""); err == nil {
		t.Error("a bad From was taken")
	}
}

type mimeDecoder = mime.WordDecoder
