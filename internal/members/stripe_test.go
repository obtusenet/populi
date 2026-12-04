// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const fakeStripeKey = "rk_test_fake"

// fakeStripe answers as Stripe does, with the shapes of the answers
// captured from a sandbox (testdata/stripe), for the calls populi makes.
// It checks every request's key, version and form.
type fakeStripe struct {
	t   *testing.T
	srv *httptest.Server

	mu sync.Mutex
	// fail, when not zero, is the status every request is answered
	// with.
	fail      int
	requests  []*http.Request
	forms     []url.Values
	prices    []map[string]any
	customers map[string]url.Values // id → the form it was made with
	idem      map[string]string     // Idempotency-Key → customer id
	sessions  map[string]map[string]any
	subs      []map[string]any
	events    []map[string]any // newest first, as Stripe lists them
	portals   []url.Values
	gone      map[string]bool // customers deleted at Stripe
	n         int
}

func fixture(t *testing.T, name string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "stripe", name))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func newFakeStripe(t *testing.T) *fakeStripe {
	f := &fakeStripe{t: t, customers: map[string]url.Values{}, idem: map[string]string{}, sessions: map[string]map[string]any{},
		gone: map[string]bool{}}
	// The sandbox's two prices, Supporter and VIP, given the lookup
	// keys populi looks for, and a yearly and an archived price that
	// must be passed over.
	for _, p := range fixture(t, "prices.json")["data"].([]any) {
		f.prices = append(f.prices, p.(map[string]any))
	}
	f.prices[0]["lookup_key"] = "vip"
	f.prices[1]["lookup_key"] = "extended"
	yearly := clone(f.prices[0])
	yearly["id"], yearly["lookup_key"] = "price_yearly", "basic"
	yearly["recurring"].(map[string]any)["interval"] = "year"
	archived := clone(f.prices[0])
	archived["id"], archived["lookup_key"], archived["active"] = "price_old", "basic", false
	f.prices = append(f.prices, yearly, archived)
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func clone(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var c map[string]any
	json.Unmarshal(b, &c)
	return c
}

func (f *fakeStripe) provider() *stripeProvider { return newStripe(fakeStripeKey, f.srv.URL) }

func (f *fakeStripe) id(prefix string) string {
	f.n++
	return fmt.Sprintf("%s_fake%04d", prefix, f.n)
}

// stripeErrorParam is an error about one parameter, as Stripe answers
// "No such customer".
func stripeErrorParam(w http.ResponseWriter, status int, code, param, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"type": "invalid_request_error", "code": code, "param": param, "message": msg}})
}

func stripeErrorBody(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"type": "invalid_request_error", "code": code, "message": msg}})
}

func (f *fakeStripe) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+fakeStripeKey {
		stripeErrorBody(w, 401, "", "Invalid API Key provided")
		return
	}
	if v := r.Header.Get("Stripe-Version"); v != StripeAPIVersion {
		f.t.Errorf("%s %s: Stripe-Version %q", r.Method, r.URL.Path, v)
	}
	if r.Method == http.MethodPost && r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		f.t.Errorf("%s %s: Content-Type %q", r.Method, r.URL.Path, r.Header.Get("Content-Type"))
	}
	r.ParseForm()
	f.requests = append(f.requests, r)
	f.forms = append(f.forms, r.Form)
	if f.fail != 0 {
		stripeErrorBody(w, f.fail, "", "failing on purpose")
		return
	}
	out := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(v)
	}
	list := func(data []map[string]any, more bool) {
		if data == nil {
			data = []map[string]any{}
		}
		out(map[string]any{"object": "list", "data": data, "has_more": more})
	}
	path := r.URL.Path
	switch {
	case r.Method == "GET" && path == "/v1/prices":
		keys := r.Form["lookup_keys[]"]
		if len(keys) > 10 {
			stripeErrorBody(w, 400, "", "lookup_keys: at most 10")
			return
		}
		var data []map[string]any
		for _, p := range f.prices {
			if k, _ := p["lookup_key"].(string); slices.Contains(keys, k) && (r.Form.Get("active") != "true" || p["active"] == true) {
				// The product is an id unless asked for whole, as Stripe does.
				if prod, ok := p["product"].(map[string]any); ok && !slices.Contains(r.Form["expand[]"], "data.product") {
					p = clone(p)
					p["product"] = prod["id"]
				}
				data = append(data, p)
			}
		}
		list(data, false)
	case r.Method == "POST" && path == "/v1/customers":
		if id, ok := f.idem[r.Header.Get("Idempotency-Key")]; ok && r.Header.Get("Idempotency-Key") != "" {
			out(map[string]any{"id": id, "object": "customer"})
			return
		}
		id := f.id("cus")
		f.customers[id] = r.Form
		f.idem[r.Header.Get("Idempotency-Key")] = id
		out(map[string]any{"id": id, "object": "customer", "email": r.Form.Get("email")})
	case r.Method == "POST" && path == "/v1/checkout/sessions":
		if _, ok := f.customers[r.Form.Get("customer")]; !ok {
			stripeErrorParam(w, 400, "resource_missing", "customer", "No such customer: '"+r.Form.Get("customer")+"'")
			return
		}
		s := fixture(f.t, "session-get.json")
		id := f.id("cs_test")
		s["id"], s["status"], s["customer"] = id, "open", r.Form.Get("customer")
		s["client_reference_id"], s["subscription"] = r.Form.Get("client_reference_id"), nil
		s["url"] = "https://checkout.stripe.test/pay/" + id
		f.sessions[id] = s
		out(s)
	case r.Method == "GET" && strings.HasPrefix(path, "/v1/checkout/sessions/"):
		s, ok := f.sessions[strings.TrimPrefix(path, "/v1/checkout/sessions/")]
		if !ok {
			stripeErrorBody(w, 404, "resource_missing", "No such checkout.session")
			return
		}
		out(s)
	case r.Method == "GET" && path == "/v1/subscriptions":
		if r.Form.Get("status") != "all" {
			f.t.Errorf("subscriptions listed without status=all: %v", r.Form)
		}
		var data []map[string]any
		for _, s := range f.subs {
			if s["customer"] == r.Form.Get("customer") {
				data = append(data, s)
			}
		}
		list(data, false)
	case r.Method == "DELETE" && strings.HasPrefix(path, "/v1/subscriptions/"):
		id := strings.TrimPrefix(path, "/v1/subscriptions/")
		for _, s := range f.subs {
			if s["id"] == id {
				s["status"] = "canceled"
				out(s)
				return
			}
		}
		stripeErrorBody(w, 404, "resource_missing", "No such subscription: '"+id+"'")
	case r.Method == "POST" && path == "/v1/billing_portal/sessions":
		if f.gone[r.Form.Get("customer")] {
			stripeErrorParam(w, 400, "resource_missing", "customer", "No such customer: '"+r.Form.Get("customer")+"'")
			return
		}
		f.portals = append(f.portals, r.Form)
		out(map[string]any{"id": f.id("bps"), "object": "billing_portal.session",
			"url": "https://billing.stripe.test/p/session/x", "return_url": r.Form.Get("return_url")})
	case r.Method == "GET" && path == "/v1/events":
		limit, _ := strconv.Atoi(r.Form.Get("limit"))
		if limit < 1 || limit > 100 {
			limit = 10
		}
		types := r.Form["types[]"]
		if len(types) > 20 {
			stripeErrorBody(w, 400, "", "types: at most 20")
			return
		}
		var evs []map[string]any
		for _, e := range f.events {
			if len(types) == 0 || slices.Contains(types, e["type"].(string)) {
				evs = append(evs, e)
			}
		}
		if before := r.Form.Get("ending_before"); before != "" {
			i := slices.IndexFunc(evs, func(e map[string]any) bool { return e["id"] == before })
			if i < 0 {
				stripeErrorBody(w, 404, "resource_missing", "No such notification: '"+before+"'")
				return
			}
			// The newer ones nearest the cursor, newest first.
			newer := evs[:i]
			from := max(0, len(newer)-limit)
			list(newer[from:], from > 0)
			return
		}
		list(evs[:min(limit, len(evs))], len(evs) > limit)
	default:
		stripeErrorBody(w, 404, "", "Unrecognized request URL ("+r.Method+": "+path+")")
	}
}

// subscription adds a subscription of the customer, in the captured
// shape, at the price, with that status, made at created and paid to
// end.
func (f *fakeStripe) subscription(customer, price, status string, created, end int64) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := fixture(f.t, "subscription.json")
	id := f.id("sub")
	s["id"], s["customer"], s["status"], s["created"] = id, customer, status, created
	item := s["items"].(map[string]any)["data"].([]any)[0].(map[string]any)
	for _, p := range f.prices {
		if p["id"] == price {
			item["price"] = clone(p)
		}
	}
	item["current_period_end"] = end
	f.subs = append(f.subs, s)
	return id
}

// event adds an event, the newest, about the customer.
func (f *fakeStripe) event(typ, customer string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.id("evt")
	obj := map[string]any{"object": "subscription", "id": "sub_x", "customer": customer}
	if strings.HasPrefix(typ, "customer.") && !strings.HasPrefix(typ, "customer.subscription.") {
		obj = map[string]any{"object": "customer", "id": customer}
	}
	e := map[string]any{"id": id, "object": "event", "type": typ, "created": 1796339000 + f.n,
		"api_version": "2025-08-27.basil", "data": map[string]any{"object": obj}}
	f.events = append([]map[string]any{e}, f.events...)
	return id
}

func (f *fakeStripe) last() (*http.Request, url.Values) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[len(f.requests)-1], f.forms[len(f.forms)-1]
}

// The captured answers decode as populi reads them.
func TestStripeFixturesDecode(t *testing.T) {
	var sub stripeSubscription
	b, _ := json.Marshal(fixture(t, "subscription.json"))
	if err := json.Unmarshal(b, &sub); err != nil || sub.ID == "" || len(sub.Items.Data) != 1 ||
		sub.Items.Data[0].CurrentPeriodEnd == 0 || sub.Items.Data[0].Price.productID() == "" {
		t.Errorf("subscription: %+v %v", sub, err)
	}
	var evs struct {
		Data []stripeEvent `json:"data"`
	}
	b, _ = json.Marshal(fixture(t, "events.json"))
	if err := json.Unmarshal(b, &evs); err != nil || len(evs.Data) == 0 {
		t.Fatalf("events: %v", err)
	}
	for _, e := range evs.Data {
		if e.customer() == "" && e.Type != "checkout.session.expired" {
			t.Errorf("event %s %s: no customer", e.ID, e.Type)
		}
	}
	var prices struct {
		Data []stripePrice `json:"data"`
	}
	b, _ = json.Marshal(fixture(t, "prices.json"))
	if err := json.Unmarshal(b, &prices); err != nil || len(prices.Data) != 2 || prices.Data[0].productID() == "" ||
		prices.Data[0].Recurring.Interval != "month" {
		t.Errorf("prices: %+v %v", prices, err)
	}
}

func TestStripePrices(t *testing.T) {
	f := newFakeStripe(t)
	got, err := f.provider().Prices(context.Background(), []string{"basic", "extended", "vip"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["vip"].Amount != 200 || got["extended"].Amount != 100 || got["vip"].Currency != "usd" ||
		got["vip"].Interval != "month" || got["vip"].Product == "" || got["vip"].Product == got["extended"].Product {
		t.Errorf("prices: %+v", got)
	}
	// The product's description, for the pages.
	if got["vip"].Description != "Access content available to Free and Supporter levels, plus exclusive VIP content." ||
		got["extended"].Description == "" {
		t.Errorf("descriptions: %q %q", got["vip"].Description, got["extended"].Description)
	}
	if _, ok := got["basic"]; ok {
		t.Error("a yearly or archived price was taken")
	}
	// More than ten levels: asked ten at a time.
	many := make([]string, 23)
	for i := range many {
		many[i] = fmt.Sprintf("l%d", i)
	}
	n := len(f.requests)
	if _, err := f.provider().Prices(context.Background(), many); err != nil || len(f.requests)-n != 3 {
		t.Errorf("23 levels: %d requests, %v", len(f.requests)-n, err)
	}
}

func TestStripeCustomerAndCheckout(t *testing.T) {
	f := newFakeStripe(t)
	p := f.provider()
	ctx := context.Background()
	cus, err := p.NewCustomer(ctx, "a@x.test", "A", "populi-customer-a@x.test")
	if err != nil {
		t.Fatal(err)
	}
	req, form := f.last()
	if req.Header.Get("Idempotency-Key") != "populi-customer-a@x.test" || form.Get("email") != "a@x.test" ||
		form.Get("name") != "A" || form.Get("metadata[populi_member]") != "a@x.test" {
		t.Errorf("customer: %v %v", req.Header, form)
	}
	// The same request again makes no second customer.
	if again, _ := p.NewCustomer(ctx, "a@x.test", "A", "populi-customer-a@x.test"); again != cus {
		t.Errorf("a retry made %s, not %s", again, cus)
	}
	u, err := p.Checkout(ctx, CheckoutRequest{Customer: cus, Member: "a@x.test", Price: "price_1",
		SuccessURL: "https://site.test/account?paid={CHECKOUT_SESSION_ID}", CancelURL: "https://site.test/subscribe"})
	if err != nil || !strings.HasPrefix(u, "https://checkout.stripe.test/pay/cs_test_") {
		t.Fatalf("checkout: %q %v", u, err)
	}
	_, form = f.last()
	for k, want := range map[string]string{
		"mode": "subscription", "customer": cus, "client_reference_id": "a@x.test",
		"line_items[0][price]": "price_1", "line_items[0][quantity]": "1",
		"success_url": "https://site.test/account?paid={CHECKOUT_SESSION_ID}", "cancel_url": "https://site.test/subscribe",
		"subscription_data[metadata][populi_member]": "a@x.test",
	} {
		if form.Get(k) != want {
			t.Errorf("checkout %s = %q, want %q", k, form.Get(k), want)
		}
	}
	id := strings.TrimPrefix(u, "https://checkout.stripe.test/pay/")
	res, err := p.CheckoutResult(ctx, id)
	if err != nil || res.Complete || res.Member != "a@x.test" || res.Customer != cus {
		t.Errorf("open: %+v %v", res, err)
	}
	f.mu.Lock()
	f.sessions[id]["status"], f.sessions[id]["subscription"] = "complete", "sub_1"
	f.mu.Unlock()
	if res, _ := p.CheckoutResult(ctx, id); !res.Complete {
		t.Errorf("complete: %+v", res)
	}
	// An id that is no session's never reaches a path.
	for _, bad := range []string{"", "cs_", "sub_1", "cs_../../v1/customers", "cs_a?b"} {
		if _, err := p.CheckoutResult(ctx, bad); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
	if _, err := p.CheckoutResult(ctx, "cs_test_none"); !isStripeCode(err, "resource_missing") {
		t.Errorf("no such session: %v", err)
	}
}

// The subscription that counts, and the level from its product.
func TestStripeBilling(t *testing.T) {
	f := newFakeStripe(t)
	p := f.provider()
	ctx := context.Background()
	prices, _ := p.Prices(ctx, []string{"extended", "vip"})
	products := LevelProducts(prices)
	end := time.Date(2027, 1, 3, 12, 0, 0, 0, time.UTC)

	b, err := p.Billing(ctx, "cus_none", products)
	if err != nil || b != (Billing{Provider: "stripe", Customer: "cus_none"}) {
		t.Errorf("no subscription: %+v %v", b, err)
	}
	// An ended subscription, and a newer active one: the active one.
	f.subscription("cus_a", prices["extended"].ID, "canceled", 100, 200)
	sub := f.subscription("cus_a", prices["vip"].ID, "active", 300, end.Unix())
	b, err = p.Billing(ctx, "cus_a", products)
	want := Billing{Provider: "stripe", Customer: "cus_a", Subscription: sub, Status: "active", Level: "vip", PaidThrough: end}
	if err != nil || b != want {
		t.Errorf("active: %+v %v, want %+v", b, err, want)
	}
	// past_due still gives the level; a newer incomplete one does not
	// take its place.
	f.subscription("cus_b", prices["extended"].ID, "past_due", 100, end.Unix())
	f.subscription("cus_b", prices["vip"].ID, "incomplete", 300, end.Unix())
	if b, _ := p.Billing(ctx, "cus_b", products); b.Status != "past_due" || b.Level != "extended" {
		t.Errorf("past_due: %+v", b)
	}
	// Only ended ones: the status, no subscription, no level.
	f.subscription("cus_c", prices["vip"].ID, "canceled", 100, end.Unix())
	if b, _ := p.Billing(ctx, "cus_c", products); b != (Billing{Provider: "stripe", Customer: "cus_c", Status: "canceled"}) {
		t.Errorf("ended: %+v", b)
	}
	// A level's new price, the lookup key moved to it: a member on the
	// old price keeps the level, by its product.
	f.mu.Lock()
	newPrice := clone(f.prices[0])
	newPrice["id"], newPrice["unit_amount"] = "price_vip_new", 300
	f.prices[0]["lookup_key"] = nil
	f.prices = append([]map[string]any{newPrice}, f.prices...)
	f.mu.Unlock()
	prices2, _ := p.Prices(ctx, []string{"extended", "vip"})
	if prices2["vip"].ID != "price_vip_new" {
		t.Fatalf("the new price: %+v", prices2["vip"])
	}
	if b, _ := p.Billing(ctx, "cus_a", LevelProducts(prices2)); b.Level != "vip" {
		t.Errorf("the old price: %+v", b)
	}
	// A product that is no level's: a subscription, no level.
	if b, _ := p.Billing(ctx, "cus_a", map[string]string{"extended": prices["extended"].Product}); b.Level != "" || b.Subscription != sub {
		t.Errorf("another product: %+v", b)
	}
}

func TestStripePortalAndCancel(t *testing.T) {
	f := newFakeStripe(t)
	p := f.provider()
	ctx := context.Background()
	u, err := p.PortalURL(ctx, "cus_a", "https://site.test/account")
	if err != nil || u == "" || f.portals[0].Get("customer") != "cus_a" || f.portals[0].Get("return_url") != "https://site.test/account" {
		t.Errorf("portal: %q %v %v", u, err, f.portals)
	}
	sub := f.subscription("cus_a", "price_x", "active", 1, 2)
	if err := p.Cancel(ctx, sub); err != nil {
		t.Fatal(err)
	}
	if req, _ := f.last(); req.Method != "DELETE" || req.URL.Path != "/v1/subscriptions/"+sub {
		t.Errorf("cancel: %s %s", req.Method, req.URL.Path)
	}
	if err := p.Cancel(ctx, "sub_gone"); err != nil {
		t.Errorf("one already gone: %v", err)
	}
	if err := p.Cancel(ctx, "sub_/../x"); err == nil {
		t.Error("a bad id taken")
	}
}

// Events are read after the cursor, oldest first, over pages, and the
// cursor ends at the newest; a cursor Stripe no longer has is
// ErrCursorGone.
func TestStripeEvents(t *testing.T) {
	f := newFakeStripe(t)
	p := f.provider()
	ctx := context.Background()
	evs, cur, err := p.Events(ctx, "")
	if err != nil || evs != nil || cur != "" {
		t.Errorf("none at all: %v %q %v", evs, cur, err)
	}
	first := f.event("customer.subscription.created", "cus_0")
	evs, cur, err = p.Events(ctx, "")
	if err != nil || evs != nil || cur != first {
		t.Errorf("start: %v %q %v", evs, cur, err)
	}
	var want []string
	for i := range 250 {
		typ := "customer.subscription.updated"
		switch i % 5 {
		case 1:
			typ = "invoice.paid"
		case 2:
			typ = "customer.deleted"
		case 3:
			typ = "product.updated" // not asked for
		}
		id := f.event(typ, fmt.Sprintf("cus_%d", i))
		if typ != "product.updated" {
			want = append(want, id)
		}
	}
	n := len(f.requests)
	evs, cur, err = p.Events(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range evs {
		got = append(got, e.ID)
		if e.Customer == "" || e.At.IsZero() {
			t.Errorf("event %+v", e)
		}
	}
	if !slices.Equal(got, want) || cur != want[len(want)-1] || len(f.requests)-n != 2 {
		t.Errorf("%d events in %d requests, cursor %s; want %d ending %s", len(got), len(f.requests)-n, cur, len(want), want[len(want)-1])
	}
	_, form := f.last()
	if len(form["types[]"]) != len(stripeEventTypes) || len(stripeEventTypes) > 20 {
		t.Errorf("types: %v", form["types[]"])
	}
	// Nothing new: no events, the same cursor.
	if evs, c, err := p.Events(ctx, cur); err != nil || len(evs) != 0 || c != cur {
		t.Errorf("nothing new: %v %q %v", evs, c, err)
	}
	if _, c, err := p.Events(ctx, "evt_gone"); err != ErrCursorGone || c != "evt_gone" {
		t.Errorf("a cursor gone: %q %v", c, err)
	}
}

// Stripe failing or limiting is temporary; a refused key, or a request
// Stripe will never take, is not.
func TestStripeErrors(t *testing.T) {
	f := newFakeStripe(t)
	ctx := context.Background()
	for status, temporary := range map[int]bool{429: true, 500: true, 503: true, 400: false, 402: false} {
		f.fail = status
		_, err := f.provider().Prices(ctx, []string{"vip"})
		if err == nil || IsTemporary(err) != temporary || !strings.Contains(err.Error(), "failing on purpose") {
			t.Errorf("%d: %v (temporary %v)", status, err, IsTemporary(err))
		}
	}
	f.fail = 0
	if _, err := newStripe("rk_test_wrong", f.srv.URL).Prices(ctx, []string{"vip"}); err == nil || IsTemporary(err) ||
		strings.Contains(err.Error(), "rk_test_wrong") {
		t.Errorf("a wrong key: %v", err)
	}
	f.srv.Close()
	if _, err := f.provider().Prices(ctx, []string{"vip"}); !IsTemporary(err) {
		t.Errorf("unreachable: %v", err)
	}
}

// The provider is made from the payment section, its key read.
func TestNewPayProvider(t *testing.T) {
	if p, err := NewPayProvider(nil); p != nil || err != nil {
		t.Errorf("none: %v %v", p, err)
	}
	k := filepath.Join(t.TempDir(), "stripe.key")
	os.WriteFile(k, []byte("rk_test_x\n"), 0o640)
	p, err := NewPayProvider(&Payment{Provider: "stripe", Stripe: &Stripe{KeyFile: k}})
	if err != nil || p.Name() != "stripe" || p.(*stripeProvider).key != "rk_test_x" || p.(*stripeProvider).base != stripeAPI {
		t.Errorf("stripe: %v %v", p, err)
	}
	if _, err := NewPayProvider(&Payment{Provider: "square"}); err == nil || !strings.Contains(err.Error(), "not one of stripe") {
		t.Errorf("square: %v", err)
	}
}
