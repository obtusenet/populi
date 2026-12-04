// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"context"
	"log"
	"slices"
	"strings"
	"testing"
	"time"
)

// The poller: the first read takes the newest event as the cursor; an
// event reads its customer's subscription again, once per read however
// many name them; a customer who is no member is only kept; a failure
// keeps the cursor; a cursor Stripe no longer has reads everyone; a
// member who left with a subscription has it cancelled.
func TestPollPayments(t *testing.T) {
	h, f := payHarness(t)
	ctx := context.Background()
	s := h.svc
	var logs []string
	s.Log = log.New(logWriter(func(l string) { logs = append(logs, l) }), "", 0)
	level := func(email string) string {
		t.Helper()
		m, err := s.Store.Get(ctx, email)
		if err != nil {
			t.Fatal(err)
		}
		return h.site().LevelOf(m, time.Now(), GraceOf(s.Payment))
	}
	cursor := func() string {
		c, _ := s.Store.PayCursor(ctx, "stripe")
		return c
	}
	subsRead := func(from int, customer string) int {
		f.mu.Lock()
		defer f.mu.Unlock()
		n := 0
		for i := from; i < len(f.requests); i++ {
			if f.requests[i].URL.Path == "/v1/subscriptions" && f.forms[i].Get("customer") == customer {
				n++
			}
		}
		return n
	}
	h.member("a", "ann@example.com", "basic")
	h.member("b", "bob@example.com", "basic")
	h.member("c", "carl@example.com", "basic")
	for _, m := range []struct{ email, cus string }{{"ann@example.com", "cus_ann"}, {"bob@example.com", "cus_bob"}, {"carl@example.com", "cus_carl"}} {
		if err := s.Store.SetBilling(ctx, m.email, Billing{Provider: "stripe", Customer: m.cus}); err != nil {
			t.Fatal(err)
		}
	}
	vip := f.prices[0]["id"].(string)
	now, month := time.Now().Unix(), time.Now().AddDate(0, 1, 0).Unix()

	// Before populi read anything: the newest event is the cursor, and
	// every member is read.
	old := f.event("customer.subscription.created", "cus_old")
	if err := s.PollPayments(ctx); err != nil {
		t.Fatal(err)
	}
	if cursor() != old || subsRead(0, "cus_ann") != 1 || subsRead(0, "cus_bob") != 1 {
		t.Errorf("first read: cursor %q, ann read %d", cursor(), subsRead(0, "cus_ann"))
	}
	if evs, _ := s.Store.PayEvents(ctx, 10); len(evs) != 0 {
		t.Errorf("events before the cursor kept: %v", evs)
	}

	// Ann pays for vip: three events, two of them hers; one read of her
	// subscription.
	sub := f.subscription("cus_ann", vip, "active", now, month)
	f.event("customer.subscription.created", "cus_ann")
	f.event("invoice.paid", "cus_zed")
	newest := f.event("invoice.paid", "cus_ann")
	n := len(f.requests)
	if err := s.PollPayments(ctx); err != nil {
		t.Fatal(err)
	}
	if level("ann@example.com") != "vip" || cursor() != newest || subsRead(n, "cus_ann") != 1 || subsRead(n, "cus_bob") != 0 {
		t.Errorf("ann paid: level %q, cursor %q (want %q), read %d", level("ann@example.com"), cursor(), newest, subsRead(n, "cus_ann"))
	}
	evs, _ := s.Store.PayEvents(ctx, 10)
	if len(evs) != 3 || evs[0].Email != "ann@example.com" || !strings.HasPrefix(evs[0].Detail, "active vip through ") ||
		evs[1].Email != "" || !strings.Contains(evs[1].Detail, "cus_zed") {
		t.Errorf("events kept: %+v", evs)
	}
	if !strings.Contains(strings.Join(logs, "\n"), "ann@example.com: active vip through") {
		t.Errorf("no log of the change: %q", logs)
	}

	// Nothing new: no subscription read, the same cursor.
	n = len(f.requests)
	s.PollPayments(ctx)
	if subsRead(n, "cus_ann") != 0 || cursor() != newest {
		t.Errorf("nothing new: read %d, cursor %q", subsRead(n, "cus_ann"), cursor())
	}

	// Stripe failing: an error, and the cursor stays.
	f.mu.Lock()
	f.subs[0]["status"] = "canceled"
	f.fail = 500
	f.mu.Unlock()
	f.event("customer.subscription.deleted", "cus_ann")
	if err := s.PollPayments(ctx); err == nil || cursor() != newest || level("ann@example.com") != "vip" {
		t.Errorf("failing: %v, cursor %q, level %q", err, cursor(), level("ann@example.com"))
	}
	f.mu.Lock()
	f.fail = 0
	f.mu.Unlock()
	// Paying chose vip, so the subscription ended leaves her the free
	// level, which this site has none of: she reads as no level.
	if err := s.PollPayments(ctx); err != nil || level("ann@example.com") != "" || mustGet(t, s, "ann@example.com").Level != "vip" {
		t.Errorf("after the failure: %v, level %q", err, level("ann@example.com"))
	}

	// The cursor gone (populi stopped longer than Stripe keeps events):
	// everyone read, from the newest event on.  Ann renewed meanwhile.
	f.mu.Lock()
	f.subs[0]["status"] = "active"
	f.mu.Unlock()
	s.Store.SetPayCursor(ctx, "stripe", "evt_gone")
	if err := s.PollPayments(ctx); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	top := f.events[0]["id"]
	f.mu.Unlock()
	if level("ann@example.com") != "vip" || cursor() != top {
		t.Errorf("cursor gone: level %q, cursor %q (want %v)", level("ann@example.com"), cursor(), top)
	}

	// Carl leaves while Stripe is down: his subscription stays, and the
	// next read cancels it.
	f.subscription("cus_carl", vip, "active", now, month)
	if err := s.refreshBilling(ctx, h.site(), mustGet(t, s, "carl@example.com")); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.fail = 500
	f.mu.Unlock()
	if res := h.req("POST", "/membership/api/delete", "c", map[string]any{"confirm": true}, nil); res.StatusCode != 200 {
		t.Fatalf("delete: %d", res.StatusCode)
	}
	if c := mustGet(t, s, "carl@example.com"); c.Billing.Subscription == "" {
		t.Fatal("the cancel failed but the subscription is gone")
	}
	f.mu.Lock()
	f.fail = 0
	f.mu.Unlock()
	s.PollPayments(ctx)
	f.mu.Lock()
	st := f.subs[len(f.subs)-1]["status"]
	f.mu.Unlock()
	if c := mustGet(t, s, "carl@example.com"); c.Billing.Subscription != "" || st != "canceled" {
		t.Errorf("leaver: billing %+v, stripe %v", c.Billing, st)
	}
	_ = sub

	// populi payment sync: everyone with a customer read; a change
	// counted.
	f.mu.Lock()
	f.subs[0]["status"] = "canceled"
	f.mu.Unlock()
	r, err := s.SyncPayments(ctx)
	if err != nil || r.Read != 3 || r.Changed != 1 || r.Failed != 0 {
		t.Errorf("sync: %+v %v", r, err)
	}
	f.mu.Lock()
	f.fail = 500
	f.mu.Unlock()
	if r, err := s.SyncPayments(ctx); err == nil || r.Failed != 3 {
		t.Errorf("sync failing: %+v %v", r, err)
	}
}

func mustGet(t *testing.T, s *Service, email string) Member {
	t.Helper()
	m, err := s.Store.Get(context.Background(), email)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// logWriter makes a function of a log's lines.
type logWriter func(string)

func (w logWriter) Write(p []byte) (int, error) {
	w(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// What the pages and the panel are told: a cancel's end (Stripe's
// cancel_at, or cancel_at_period_end), whether the site takes payments,
// the customer in Stripe's Dashboard, and the events kept.
func TestPaymentFacts(t *testing.T) {
	h, f := payHarness(t)
	withAdmins(t, h)
	ctx := context.Background()
	s := h.svc
	h.member("a", "ann@example.com", "basic")
	s.Store.SetBilling(ctx, "ann@example.com", Billing{Provider: "stripe", Customer: "cus_ann"})
	vip := f.prices[0]["id"].(string)
	end := time.Now().AddDate(0, 1, 0).Truncate(time.Second).UTC()
	f.subscription("cus_ann", vip, "active", time.Now().Unix(), end.Unix())

	read := func() Billing {
		t.Helper()
		if err := s.refreshBilling(ctx, h.site(), mustGet(t, s, "ann@example.com")); err != nil {
			t.Fatal(err)
		}
		return mustGet(t, s, "ann@example.com").Billing
	}
	if b := read(); !b.Ends.IsZero() {
		t.Errorf("renewing, yet ends %v", b.Ends)
	}
	f.mu.Lock()
	f.subs[0]["cancel_at"] = end.Unix()
	f.mu.Unlock()
	if b := read(); !b.Ends.Equal(end) {
		t.Errorf("cancel_at: ends %v, want %v", b.Ends, end)
	}
	f.mu.Lock()
	f.subs[0]["cancel_at"], f.subs[0]["cancel_at_period_end"] = nil, true
	f.mu.Unlock()
	if b := read(); !b.Ends.Equal(end) {
		t.Errorf("cancel_at_period_end: ends %v, want %v", b.Ends, end)
	}

	me := h.me("a")
	pay := me["member"].(map[string]any)["payment"].(map[string]any)
	if me["payments"] != "stripe" || pay["ends"] != stamp(end) {
		t.Errorf("me: payments %v, payment %v", me["payments"], pay)
	}
	h2 := newHarness(t)
	h2.member("a", "ann@example.com", "basic")
	if m := h2.me("a"); m["payments"] != "" {
		t.Errorf("a site that takes no payments: %v", m["payments"])
	}

	if u := s.PayProvider.CustomerURL("cus_ann"); u != "https://dashboard.stripe.com/test/customers/cus_ann" {
		t.Errorf("a sandbox's customer: %q", u)
	}
	if u := newStripe("rk_live_x", "").CustomerURL("cus_ann"); u != "https://dashboard.stripe.com/customers/cus_ann" {
		t.Errorf("a live customer: %q", u)
	}
	if u := s.PayProvider.CustomerURL("cus_../x"); u != "" {
		t.Errorf("a bad id: %q", u)
	}

	f.event("customer.subscription.updated", "cus_old")
	s.PollPayments(ctx)
	f.event("customer.subscription.updated", "cus_ann")
	if err := s.PollPayments(ctx); err != nil {
		t.Fatal(err)
	}
	res := h.as("boss", "GET", "/membership/admin/api/members", nil)
	out := decode(t, readAll(res))
	a := out["members"].([]any)[0].(map[string]any)
	if out["payments"] != "stripe" || a["payment_url"] != "https://dashboard.stripe.com/test/customers/cus_ann" {
		t.Errorf("panel: payments %v, member %v", out["payments"], a)
	}
	res = h.as("boss", "GET", "/membership/admin/api/payments", nil)
	body := readAll(res)
	if res.StatusCode != 200 || !strings.Contains(body, `"email":"ann@example.com"`) ||
		!strings.Contains(body, `"type":"customer.subscription.updated"`) || !strings.Contains(body, `"provider":"stripe"`) {
		t.Errorf("api/payments: %d %s", res.StatusCode, body)
	}
	if res := h.as("editor", "GET", "/membership/admin/api/payments", nil); res.StatusCode != 403 {
		t.Errorf("api/payments for a non-admin: %d", res.StatusCode)
	}
}

// Paying for a level from the account page chooses it, as signing up
// for it does: the member's level follows a current subscription, and
// stays when it ends, so they are offered it again.  A member who is
// leaving is not changed.
func TestPayingChoosesTheLevel(t *testing.T) {
	h, f := payHarness(t)
	ctx := context.Background()
	s := h.svc
	var logs []string
	s.Log = log.New(logWriter(func(l string) { logs = append(logs, l) }), "", 0)
	h.member("a", "ann@example.com", "basic")
	s.Store.SetBilling(ctx, "ann@example.com", Billing{Provider: "stripe", Customer: "cus_ann"})
	vip := f.prices[0]["id"].(string)
	now, month := time.Now().Unix(), time.Now().AddDate(0, 1, 0).Unix()
	read := func() Member {
		t.Helper()
		if err := s.refreshBilling(ctx, h.site(), mustGet(t, s, "ann@example.com")); err != nil {
			t.Fatal(err)
		}
		return mustGet(t, s, "ann@example.com")
	}

	// Nothing paid: basic stays.
	if m := read(); m.Level != "basic" {
		t.Errorf("no subscription: level %q", m.Level)
	}
	// She pays for vip: her level is vip, said in the log.
	f.subscription("cus_ann", vip, "active", now, month)
	if m := read(); m.Level != "vip" || h.site().LevelOf(m, time.Now(), GraceOf(s.Payment)) != "vip" {
		t.Errorf("paying: level %q", m.Level)
	}
	if !slices.ContainsFunc(logs, func(l string) bool {
		return strings.Contains(l, "ann@example.com chose vip by paying for it (was basic)")
	}) {
		t.Errorf("not logged: %q", logs)
	}
	// It ends: vip stays her choice, and she reads as less.
	f.mu.Lock()
	f.subs[len(f.subs)-1]["status"] = "canceled"
	f.mu.Unlock()
	if m := read(); m.Level != "vip" || h.site().LevelOf(m, time.Now(), GraceOf(s.Payment)) == "vip" {
		t.Errorf("ended: level %q, reads %q", m.Level, h.site().LevelOf(m, time.Now(), GraceOf(s.Payment)))
	}
	// A member who asked to be deleted is left as they are.
	h.member("b", "bob@example.com", "basic")
	s.Store.SetBilling(ctx, "bob@example.com", Billing{Provider: "stripe", Customer: "cus_bob"})
	f.subscription("cus_bob", vip, "active", now, month)
	if res := h.req("POST", "/membership/api/delete", "b", map[string]any{"confirm": true}, nil); res.StatusCode != 200 {
		t.Fatalf("delete: %d", res.StatusCode)
	}
	if err := s.refreshBilling(ctx, h.site(), mustGet(t, s, "bob@example.com")); err != nil {
		t.Fatal(err)
	}
	if m := mustGet(t, s, "bob@example.com"); m.Level != "basic" {
		t.Errorf("leaving: level %q", m.Level)
	}
}
