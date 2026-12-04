// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeMailgun is Mailgun's API as far as populi uses it: it
// keeps what is sent, answers the event log from events, and keeps what
// is taken off its lists.
type fakeMailgun struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	sent    []map[string]string // the form fields, and "message"
	status  int                 // the answer to a send; 200 when 0
	events  []map[string]any
	queries []string
	deleted []string
}

const mgKey = "key-test-0123"

func newFakeMailgun(t *testing.T) *fakeMailgun {
	f := &fakeMailgun{t: t}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMailgun) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if u, p, ok := r.BasicAuth(); !ok || u != "api" || p != mgKey {
		http.Error(w, `{"message":"Invalid private key"}`, http.StatusUnauthorized)
		return
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v3/mg.example.test/messages.mime":
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, `{"message":"not multipart"}`, http.StatusBadRequest)
			return
		}
		fields := map[string]string{}
		for k, v := range r.MultipartForm.Value {
			fields[k] = v[0]
		}
		if fh := r.MultipartForm.File["message"]; len(fh) == 1 {
			fd, _ := fh[0].Open()
			b, _ := io.ReadAll(fd)
			fd.Close()
			fields["message"] = string(b)
		}
		f.sent = append(f.sent, fields)
		if f.status != 0 && f.status != http.StatusOK {
			w.WriteHeader(f.status)
			io.WriteString(w, `{"message":"no thank you"}`)
			return
		}
		fmt.Fprintf(w, `{"id":"<%d.mailgun@mg.example.test>","message":"Queued. Thank you."}`, len(f.sent))
	case r.Method == http.MethodGet && r.URL.Path == "/v3/mg.example.test/events":
		f.queries = append(f.queries, r.URL.RawQuery)
		// Two events a page; the next page's address carries where it
		// starts.
		from, _ := strconv.Atoi(r.URL.Query().Get("page"))
		to := min(from+2, len(f.events))
		items := []map[string]any{}
		if from < len(f.events) {
			items = f.events[from:to]
		}
		next := f.srv.URL + "/v3/mg.example.test/events?page=" + strconv.Itoa(to)
		json.NewEncoder(w).Encode(map[string]any{"items": items, "paging": map[string]string{"next": next}})
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v3/mg.example.test/"):
		list := strings.TrimPrefix(r.URL.Path, "/v3/mg.example.test/")
		f.deleted = append(f.deleted, list)
		if strings.HasPrefix(list, "complaints/") {
			http.Error(w, `{"message":"Address not found in complaints table"}`, http.StatusNotFound)
			return
		}
		io.WriteString(w, `{"message":"deleted"}`)
	default:
		http.NotFound(w, r)
	}
}

// mailgunConfig is a configuration of the fake, with its key in a file
// only its owner can read.
func (f *fakeMailgun) config(t *testing.T) Mail {
	t.Helper()
	key := filepath.Join(t.TempDir(), "mailgun.key")
	if err := os.WriteFile(key, []byte(mgKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return Mail{From: "Harbour <news@site.test>", Provider: "mailgun",
		Mailgun: &Mailgun{Domain: "mg.example.test", APIKeyFile: key, APIURL: f.srv.URL}}
}

// A message goes as populi built it, with tracking off and its
// token; Mailgun's id is kept.
func TestMailgunSend(t *testing.T) {
	h, site := mailSite(t)
	f := newFakeMailgun(t)
	cfg := f.config(t)
	prov, err := NewProvider(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	d := MailPublished(ctx, h.svc.Store, h.content, site, cfg, prov, GraceOf(nil), "gold:1",
		Published{Slug: "gold", Title: "Gold", Reach: []string{"vip"}}, time.Now())
	if d.Sent != 2 || d.Failed != 0 {
		t.Fatalf("sent: %+v", d)
	}
	var token, pid string
	h.svc.Store.db.QueryRow(`SELECT token, provider_id FROM mail_queue WHERE email = 'vip@example.com'`).Scan(&token, &pid)
	var got map[string]string
	for _, s := range f.sent {
		if s["to"] == "vip@example.com" {
			got = s
		}
	}
	for k, want := range map[string]string{"o:tracking": "no", "o:tracking-clicks": "no", "o:tracking-opens": "no", "v:scribe-token": token} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q", k, got[k], want)
		}
	}
	if _, test := got["o:testmode"]; test {
		t.Error("test mode without being asked")
	}
	if !strings.Contains(got["message"], "Subject: Gold") || !strings.Contains(got["message"], "List-Unsubscribe: <https://site.test/membership/unsubscribe?key=") ||
		!strings.Contains(got["message"], "Message-ID: <"+token+"@site.test>") {
		t.Errorf("the message:\n%s", got["message"])
	}
	if !strings.HasSuffix(pid, ".mailgun@mg.example.test") || strings.HasPrefix(pid, "<") {
		t.Errorf("Mailgun's id: %q", pid)
	}
}

// Test mode and tracking when asked for; the answers Mailgun gives that
// may pass are sent again, the others not.
func TestMailgunOptionsAndErrors(t *testing.T) {
	f := newFakeMailgun(t)
	cfg := f.config(t)
	cfg.Mailgun.TestMode, cfg.Mailgun.Tracking = true, true
	prov, err := NewProvider(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := prov.Send(ctx, Outgoing{To: "a@x.test", Token: "t", Message: []byte("Subject: x\r\n\r\nx\r\n")}); err != nil {
		t.Fatal(err)
	}
	if s := f.sent[0]; s["o:testmode"] != "yes" || s["o:tracking"] != "yes" {
		t.Errorf("fields: %v", s)
	}
	for status, temporary := range map[int]bool{400: false, 403: false, 404: false, 401: true, 420: true, 429: true, 500: true, 503: true} {
		f.status = status
		_, err := prov.Send(ctx, Outgoing{To: "a@x.test", Message: []byte("x")})
		if err == nil || IsTemporary(err) != temporary || !strings.Contains(err.Error(), "no thank you") {
			t.Errorf("%d: %v (temporary %v)", status, err, IsTemporary(err))
		}
	}
	// Nothing listening: may pass.
	cfg.Mailgun.APIURL = "http://127.0.0.1:1"
	p2, _ := NewProvider(cfg)
	if _, err := p2.Send(ctx, Outgoing{To: "a@x.test", Message: []byte("x")}); !IsTemporary(err) {
		t.Errorf("no Mailgun: %v", err)
	}
}

// The event log, read page by page from the cursor less half an hour:
// a permanent failure is a hard bounce, a complaint and an unsubscribe
// complaints; a temporary failure is left to Mailgun.
func TestMailgunEvents(t *testing.T) {
	f := newFakeMailgun(t)
	prov, err := NewProvider(f.config(t))
	if err != nil {
		t.Fatal(err)
	}
	t0 := float64(time.Now().Add(-2 * time.Hour).Unix())
	f.events = []map[string]any{
		{"id": "e1", "event": "failed", "severity": "temporary", "timestamp": t0, "recipient": "a@x.test"},
		{"id": "e2", "event": "failed", "severity": "permanent", "timestamp": t0 + 60, "recipient": "a@x.test",
			"reason": "bounce", "user-variables": map[string]any{"scribe-token": "tok1"},
			"delivery-status": map[string]any{"code": 550, "message": "5.1.1 no such user"}},
		{"id": "e3", "event": "complained", "timestamp": t0 + 120, "recipient": "b@x.test"},
		{"id": "e4", "event": "unsubscribed", "timestamp": t0 + 180, "recipient": "c@x.test"},
	}
	evs, next, err := prov.(EventSource).Events(context.Background(), strconv.FormatFloat(t0, 'f', 3, 64))
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 3 || evs[0].Kind != BounceHard || evs[0].Token != "tok1" || evs[0].ID != "mailgun:e2" ||
		evs[0].Detail != "550 bounce 5.1.1 no such user" || evs[1].Kind != BounceComplaint || evs[2].Kind != BounceComplaint {
		t.Errorf("events: %+v", evs)
	}
	// The events are two hours old: the cursor moves on to half an
	// hour ago, not to the last of them.
	if c, _ := strconv.ParseFloat(next, 64); c < float64(time.Now().Add(-31*time.Minute).Unix()) || c > float64(time.Now().Add(-29*time.Minute).Unix()) {
		t.Errorf("next cursor %s, want about half an hour ago", next)
	}
	q := f.queries[0]
	for _, want := range []string{"begin=" + strconv.FormatInt(int64(t0)-1800, 10), "ascending=yes", "limit=300", "event=failed+OR+complained+OR+unsubscribed"} {
		if !strings.Contains(q, want) {
			t.Errorf("the first query %q lacks %s", q, want)
		}
	}
	if len(f.queries) != 3 {
		t.Errorf("%d pages read, want 3 (two full, one empty)", len(f.queries))
	}
}

// The service reads the event log on its timer and records what it
// says against the members and their messages, once; a member who turns
// mail on again is taken off Mailgun's lists.
func TestMailgunPollAndUnsuppress(t *testing.T) {
	h, site := mailSite(t)
	f := newFakeMailgun(t)
	cfg := f.config(t)
	prov, err := NewProvider(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h.svc.Mail, h.svc.Provider = cfg, prov
	ctx := context.Background()
	MailPublished(ctx, h.svc.Store, h.content, site, cfg, prov, GraceOf(nil), "gold:1",
		Published{Slug: "gold", Reach: []string{"vip"}}, time.Now())
	var token string
	var qid int64
	h.svc.Store.db.QueryRow(`SELECT id, token FROM mail_queue WHERE email = 'vip@example.com'`).Scan(&qid, &token)
	now := float64(time.Now().Unix())
	f.events = []map[string]any{
		{"id": "b1", "event": "failed", "severity": "permanent", "timestamp": now, "recipient": "vip@example.com",
			"user-variables": map[string]any{"scribe-token": token}},
	}
	h.svc.pollEvents(ctx)
	h.svc.pollEvents(ctx) // the same events again
	m, _ := h.svc.Store.Get(ctx, "vip@example.com")
	var n int
	var gotQ int64
	var source string
	h.svc.Store.db.QueryRow(`SELECT count(*), max(queue_id), max(source) FROM mail_bounces`).Scan(&n, &gotQ, &source)
	if m.MailState != MailBounced || n != 1 || gotQ != qid || source != "mailgun" {
		t.Errorf("state %s, %d bounces, queue %d (want %d), source %s", m.MailState, n, gotQ, qid, source)
	}
	if c, _ := h.svc.Store.Cursor(ctx, "mailgun"); c == "" {
		t.Error("no cursor kept")
	}
	// The member turns mail on again.
	h.sessions["v"] = "vip@example.com"
	res := h.req("POST", "/membership/api/mail", "v", map[string]any{"on": true}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("mail on: %d %s", res.StatusCode, readAll(res))
	}
	if got := strings.Join(f.deleted, " "); got != "bounces/vip@example.com complaints/vip@example.com unsubscribes/vip@example.com" {
		t.Errorf("taken off %q", got)
	}
	if m, _ := h.svc.Store.Get(ctx, "vip@example.com"); m.MailState != MailOK {
		t.Errorf("mail on again: %s", m.MailState)
	}
}

// mail.mailgun's settings.
func TestMailgunConfig(t *testing.T) {
	key := filepath.Join(t.TempDir(), "k")
	os.WriteFile(key, []byte("k\n"), 0o600)
	open := filepath.Join(t.TempDir(), "open")
	os.WriteFile(open, []byte("k\n"), 0o644)
	for _, c := range []struct {
		mg   *Mailgun
		want string
	}{
		{nil, "needs mail.mailgun"},
		{&Mailgun{APIKeyFile: key}, "mail.mailgun.domain"},
		{&Mailgun{Domain: "mg.x.test"}, "api_key_file is required"},
		{&Mailgun{Domain: "mg.x.test", APIKeyFile: key, Region: "mars"}, "us or eu"},
		{&Mailgun{Domain: "mg.x.test", APIKeyFile: key, APIURL: "ftp://x"}, "api_url"},
		{&Mailgun{Domain: "mg.x.test", APIKeyFile: key, Poll: -time.Second}, "negative"},
		{&Mailgun{Domain: "mg.x.test", APIKeyFile: key, Region: "EU"}, ""},
	} {
		err := Mail{From: "a@x.test", Provider: "mailgun", Mailgun: c.mg}.check()
		if (c.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.mg, err, c.want)
		}
	}
	if _, err := NewProvider(Mail{Provider: "mailgun", Mailgun: &Mailgun{Domain: "mg.x.test", APIKeyFile: open}}); err == nil {
		t.Error("a key file others can read was taken")
	}
	mg := &Mailgun{Region: "eu"}
	if mg.base() != "https://api.eu.mailgun.net" || (&Mailgun{}).base() != "https://api.mailgun.net" || (&Mailgun{}).PollEvery() != 10*time.Minute {
		t.Errorf("defaults: %s %s", mg.base(), (&Mailgun{}).base())
	}
}

// A From domain that neither the Mailgun domain nor the bounce address
// shares an organizational domain with is warned of: DMARC fails it.
func TestMailAlignmentWarnings(t *testing.T) {
	mg := func(from, domain string) Mail {
		return Mail{From: from, Provider: "mailgun", Mailgun: &Mailgun{Domain: domain}}
	}
	for _, c := range []struct {
		m    Mail
		warn bool
	}{
		{mg("News <news@x0001.scrapnfun.com>", "sandbox0123.mailgun.org"), true},
		{mg("news@scrapnfun.com", "scrapnfun.com"), false},
		{mg("news@scrapnfun.com", "mg.scrapnfun.com"), false},
		{mg("news@x0001.scrapnfun.com", "mg.scrapnfun.com"), false},
		{Mail{From: "news@site.test", Bounces: "bounce@site.test"}, false},
		{Mail{From: "news@site.test", Bounces: "bounce@mail.site.test"}, false},
		{Mail{From: "news@site.test", Bounces: "bounce@other.test"}, true},
		{Mail{From: "news@site.test"}, false},
	} {
		w := c.m.Warnings()
		if (len(w) > 0) != c.warn {
			t.Errorf("%+v: %q", c.m, w)
		}
		if c.warn && !strings.Contains(w[0], "DMARC") {
			t.Errorf("the warning: %q", w[0])
		}
	}
	if orgDomain("a.b.example.com.") != "example.com" || orgDomain("example.com") != "example.com" {
		t.Error("orgDomain")
	}
}
