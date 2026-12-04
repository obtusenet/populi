// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"testing"
	"time"
)

// The level a member reads as: a grant, a current subscription, their
// own unpaid level, the free level, or none.
func TestLevelOf(t *testing.T) {
	site := Site{Access: []Level{{Name: "basic"}, {Name: "supporter", Paid: true}, {Name: "vip", Paid: true}},
		Membership: &Membership{}}
	free := site
	free.Membership = &Membership{Free: "basic"}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	grace := 72 * time.Hour
	paid := func(status, level string, through time.Time) Member {
		return Member{State: StateActive, Level: "vip",
			Billing: Billing{Provider: "stripe", Customer: "cus", Subscription: "sub", Status: status, Level: level, PaidThrough: through}}
	}
	for _, c := range []struct {
		name string
		site Site
		m    Member
		want string
	}{
		{"an unpaid level of their own", site, Member{State: StateActive, Level: "basic"}, "basic"},
		{"a paid level chosen, not paid, no free level", site, Member{State: StateActive, Level: "vip"}, ""},
		{"a paid level chosen, not paid", free, Member{State: StateActive, Level: "vip"}, "basic"},
		{"active", free, paid("active", "vip", now.AddDate(0, 0, 20)), "vip"},
		{"active, a downgrade scheduled: still the level paid for", free, paid("active", "vip", now.Add(time.Hour)), "vip"},
		{"active, the renewal not settled yet", free, paid("active", "vip", now.Add(-2*time.Hour)), "vip"},
		{"past_due within the grace", free, paid("past_due", "supporter", now.Add(-48*time.Hour)), "supporter"},
		{"past_due past the grace", free, paid("past_due", "supporter", now.Add(-73*time.Hour)), "basic"},
		{"active but paid through long ago (populi did not hear)", free, paid("active", "vip", now.AddDate(0, -1, 0)), "basic"},
		{"trialing", free, paid("trialing", "vip", now.AddDate(0, 0, 3)), "vip"},
		{"canceled", free, paid("canceled", "vip", now.AddDate(0, 0, 3)), "basic"},
		{"unpaid", free, paid("unpaid", "vip", now.AddDate(0, 0, 3)), "basic"},
		{"incomplete", free, paid("incomplete", "vip", now.AddDate(0, 0, 3)), "basic"},
		{"no period end", free, paid("active", "vip", time.Time{}), "basic"},
		{"a product that is no level's", free, paid("active", "", now.AddDate(0, 0, 3)), "basic"},
		{"a level the site no longer has", free, paid("active", "gold", now.AddDate(0, 0, 3)), "basic"},
		{"the subscription's level, now unpaid", Site{Access: []Level{{Name: "basic"}, {Name: "vip"}}, Membership: &Membership{}},
			paid("active", "vip", now.AddDate(0, 0, 3)), "vip"},
		{"a grant", free, Member{State: StateActive, Level: "basic", Grant: Grant{Level: "vip"}}, "vip"},
		{"a grant over a lapsed subscription", free, func() Member {
			m := paid("canceled", "supporter", now)
			m.Grant.Level = "vip"
			return m
		}(), "vip"},
		{"a grant of a level gone", free, Member{State: StateActive, Level: "basic", Grant: Grant{Level: "gold"}}, "basic"},
		{"asked to be deleted", free, func() Member { m := paid("active", "vip", now.AddDate(0, 0, 3)); m.State = StateDeleting; return m }(), ""},
	} {
		if got := c.site.LevelOf(c.m, now, grace); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// payHarness is the test site with the fake Stripe taking payments.
func payHarness(t *testing.T) (*harness, *fakeStripe) {
	h := newHarness(t)
	f := newFakeStripe(t)
	h.svc.Payment = &Payment{Provider: "stripe"}
	h.svc.PayProvider = f.provider()
	return h, f
}

func decode(t *testing.T, body string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("%q: %v", body, err)
	}
	return m
}

func TestPrices(t *testing.T) {
	h := newHarness(t)
	res := h.req("GET", "/membership/api/prices", "", nil, nil)
	if body := readAll(res); res.StatusCode != 200 || body != `{"prices":[],"provider":""}`+"\n" {
		t.Errorf("no provider: %d %s", res.StatusCode, body)
	}
	h, f := payHarness(t)
	res = h.req("GET", "/membership/api/prices", "", nil, nil)
	body := readAll(res)
	if res.StatusCode != 200 || !strings.Contains(body, `"provider":"stripe"`) ||
		!strings.Contains(body, `{"level":"vip","label":"VIP","amount":200,"currency":"usd","interval":"month",`+
			`"description":"Access content available to Free and Supporter levels, plus exclusive VIP content."}`) ||
		strings.Contains(body, "basic") {
		t.Errorf("prices: %d %s", res.StatusCode, body)
	}
	// Kept a while: no second call to Stripe.
	n := len(f.requests)
	h.req("GET", "/membership/api/prices", "", nil, nil)
	if len(f.requests) != n {
		t.Errorf("asked again: %d requests", len(f.requests)-n)
	}
	// Stripe failing: 503 once the prices are old, the detail not shown.
	h.svc.Now = func() time.Time { return time.Now().Add(pricesFor + time.Second) }
	f.fail = 500
	res = h.req("GET", "/membership/api/prices", "", nil, nil)
	if body := readAll(res); res.StatusCode != 503 || strings.Contains(body, "failing on purpose") {
		t.Errorf("Stripe failing: %d %s", res.StatusCode, body)
	}
}

// A member pays for vip: a customer made once, Stripe's page, the
// return checked with Stripe, and the level open at once; the portal;
// leaving cancels.
func TestPayFlow(t *testing.T) {
	h, f := payHarness(t)
	ctx := context.Background()
	post := func(cookie, path string, body any) (int, map[string]any) {
		res := h.req("POST", "/membership/"+path, cookie, body, nil)
		b := readAll(res)
		var m map[string]any
		json.Unmarshal([]byte(b), &m)
		return res.StatusCode, m
	}
	// Not signed in; not a member.
	if code, _ := post("", "api/pay", map[string]any{"level": "vip"}); code != 401 {
		t.Errorf("signed out: %d", code)
	}
	h.sessions["s"] = "stranger@example.com"
	if code, _ := post("s", "api/pay", map[string]any{"level": "vip"}); code != 403 {
		t.Errorf("not a member: %d", code)
	}
	// Signed up for vip: not theirs yet.
	h.sessions["a"] = "ann@example.com"
	res := h.req("POST", "/membership/api/signup", "a", map[string]any{"name": "Ann", "level": "vip", "license": termsV1}, nil)
	if body := readAll(res); res.StatusCode != 200 || !strings.Contains(body, `"pay":true`) || !strings.Contains(body, `"level":""`) {
		t.Fatalf("signup: %d %s", res.StatusCode, body)
	}
	if code := h.check("a", "/members/gold.html"); code != 403 {
		t.Errorf("vip page before paying: %d", code)
	}
	if code, m := post("a", "api/pay", map[string]any{"level": "basic"}); code != 400 {
		t.Errorf("an unpaid level: %d %v", code, m)
	}
	code, m := post("a", "api/pay", map[string]any{"level": "vip"})
	u, _ := m["url"].(string)
	if code != 200 || !strings.HasPrefix(u, "https://checkout.stripe.test/pay/cs_test_") {
		t.Fatalf("pay: %d %v", code, m)
	}
	ann, _ := h.svc.Store.Get(ctx, "ann@example.com")
	cus := ann.Billing.Customer
	if ann.Billing.Provider != "stripe" || !strings.HasPrefix(cus, "cus_") || ann.Billing.Subscription != "" {
		t.Errorf("billing after pay: %+v", ann.Billing)
	}
	_, form := f.last()
	if form.Get("customer") != cus || form.Get("client_reference_id") != "ann@example.com" ||
		form.Get("success_url") != "https://site.test/account.html?paid={CHECKOUT_SESSION_ID}" ||
		form.Get("cancel_url") != "https://site.test/subscribe.html" || form.Get("line_items[0][price]") == "" {
		t.Errorf("checkout form: %v", form)
	}
	// Starting again (the page left, say) makes no second customer.
	post("a", "api/pay", map[string]any{"level": "vip"})
	if len(f.customers) != 1 {
		t.Errorf("%d customers", len(f.customers))
	}
	session := strings.TrimPrefix(u, "https://checkout.stripe.test/pay/")

	// Back before paying: refused, nothing changes.
	if code, m := post("a", "api/pay/done", map[string]any{"session": session}); code != 409 {
		t.Errorf("not paid: %d %v", code, m)
	}
	// Stripe takes the payment.
	price := f.prices[0]["id"].(string)
	sub := f.subscription(cus, price, "active", time.Now().Unix(), time.Now().AddDate(0, 1, 0).Unix())
	f.mu.Lock()
	f.sessions[session]["status"], f.sessions[session]["subscription"] = "complete", sub
	f.mu.Unlock()
	// Another member bringing back Ann's payment gets nothing.
	h.member("b", "bob@example.com", "basic")
	bob, _ := h.svc.Store.Get(ctx, "bob@example.com")
	h.svc.Store.SetBilling(ctx, "bob@example.com", Billing{Provider: "stripe", Customer: "cus_bob"})
	if code, _ := post("b", "api/pay/done", map[string]any{"session": session}); code != 403 {
		t.Errorf("someone else's payment: %d", code)
	}
	if b, _ := h.svc.Store.Get(ctx, "bob@example.com"); b.Billing.Subscription != "" || b.Level != bob.Level {
		t.Errorf("bob changed: %+v", b)
	}
	if code, m := post("a", "api/pay/done", map[string]any{"session": "cs_../x"}); code != 502 {
		t.Errorf("a bad session id: %d %v", code, m)
	}
	code, m = post("a", "api/pay/done", map[string]any{"session": session})
	if code != 200 || m["level"] != "vip" {
		t.Fatalf("done: %d %v", code, m)
	}
	if code := h.check("a", "/members/gold.html"); code != 200 {
		t.Errorf("vip page once paid: %d", code)
	}
	me := h.me("a")["member"].(map[string]any)
	pay := me["payment"].(map[string]any)
	if me["level"] != "vip" || pay["status"] != "active" || pay["level"] != "vip" || pay["paid_through"] == nil {
		t.Errorf("me: %v", me)
	}
	// Paid: a second payment is refused, to the portal instead.
	if code, m := post("a", "api/pay", map[string]any{"level": "vip"}); code != 409 || m["portal"] != true {
		t.Errorf("pay again: %d %v", code, m)
	}
	code, m = post("a", "api/pay/portal", map[string]any{})
	if code != 200 || m["url"] == "" || f.portals[0].Get("customer") != cus ||
		f.portals[0].Get("return_url") != "https://site.test/account.html" {
		t.Errorf("portal: %d %v %v", code, m, f.portals)
	}
	if code, _ := post("b", "api/pay/portal", map[string]any{}); code != 200 {
		t.Errorf("bob's portal: %d", code)
	}
	h.sessions["c"] = "carl@example.com"
	h.member("c", "carl@example.com", "basic")
	if code, _ := post("c", "api/pay/portal", map[string]any{}); code != 409 {
		t.Errorf("a member who never paid: %d", code)
	}
	// Leaving ends the subscription at once.
	if code, m := post("a", "api/delete", map[string]any{"confirm": true}); code != 200 {
		t.Fatalf("delete: %d %v", code, m)
	}
	f.mu.Lock()
	st := f.subs[len(f.subs)-1]["status"]
	f.mu.Unlock()
	ann, _ = h.svc.Store.Get(ctx, "ann@example.com")
	if st != "canceled" || ann.Billing.Subscription != "" || ann.Billing.Status != "canceled" || ann.Billing.Customer != cus {
		t.Errorf("after delete: stripe %v, billing %+v", st, ann.Billing)
	}
	if code, _ := post("a", "api/pay", map[string]any{"level": "vip"}); code != 403 {
		t.Errorf("pay after delete: %d", code)
	}
}

// Without a payment provider the payment API is not there; with one, a
// paid level with no price at Stripe cannot be paid for.
func TestPayRefusals(t *testing.T) {
	h := newHarness(t)
	h.member("a", "ann@example.com", "basic")
	if res := h.req("POST", "/membership/api/pay", "a", map[string]any{"level": "vip"}, nil); res.StatusCode != 404 {
		t.Errorf("no provider: %d", res.StatusCode)
	}
	h, f := payHarness(t)
	h.member("a", "ann@example.com", "basic")
	f.mu.Lock()
	f.prices[0]["lookup_key"] = "gold"
	f.mu.Unlock()
	res := h.req("POST", "/membership/api/pay", "a", map[string]any{"level": "vip"}, nil)
	if body := readAll(res); res.StatusCode != 503 || !strings.Contains(body, "cannot be paid for yet") {
		t.Errorf("no price: %d %s", res.StatusCode, body)
	}
	// From another site: refused before anything is asked of Stripe.
	n := len(f.requests)
	res = h.req("POST", "/membership/api/pay", "a", map[string]any{"level": "vip"}, map[string]string{"Origin": "https://evil.test"})
	if res.StatusCode != 403 || len(f.requests) != n {
		t.Errorf("cross-site: %d, %d requests", res.StatusCode, len(f.requests)-n)
	}
}

// The administrator's grant: a paid level given in the panel opens its
// pages without payment and touches nothing at Stripe; setting an
// unpaid level ends it.
func TestAdminGrant(t *testing.T) {
	h, f := payHarness(t)
	withAdmins(t, h)
	h.member("a", "ann@example.com", "basic")
	n := len(f.requests)
	post := func(what string, body any) (int, string) {
		res := h.as("boss", "POST", "/membership/admin/api/"+what, body)
		return res.StatusCode, readAll(res)
	}
	if code, body := post("level", map[string]any{"email": "ann@example.com", "level": "vip"}); code != 200 {
		t.Fatalf("grant: %d %s", code, body)
	}
	m, _ := h.svc.Store.Get(context.Background(), "ann@example.com")
	if m.Grant.Level != "vip" || m.Grant.By != "boss@editors.test" || m.Level != "basic" || len(f.requests) != n {
		t.Errorf("granted: %+v, %d requests", m, len(f.requests)-n)
	}
	if code := h.check("a", "/members/gold.html"); code != 200 {
		t.Errorf("vip page by grant: %d", code)
	}
	res := h.as("boss", "GET", "/membership/admin/api/members", nil)
	list := decode(t, readAll(res))["members"].([]any)
	if a := list[0].(map[string]any); a["reads"] != "vip" || a["grant"] != "vip" || a["grant_by"] != "boss@editors.test" {
		t.Errorf("panel: %v", a)
	}
	post("level", map[string]any{"email": "ann@example.com", "level": "basic"})
	m, _ = h.svc.Store.Get(context.Background(), "ann@example.com")
	if m.Grant.Level != "" || h.check("a", "/members/gold.html") != 403 {
		t.Errorf("grant ended: %+v", m.Grant)
	}
}

// Mail goes to a paid level's members while their subscription is
// current, and not once it lapsed.
func TestMailFollowsPayment(t *testing.T) {
	h, site := mailSite(t)
	ctx := context.Background()
	now := time.Now()
	h.svc.Store.Create(ctx, Member{Email: "payer@example.com", Level: "vip", MailPosts: true,
		LicenseVersion: termsV1, LicenseAnswer: LicenseAccepted}, now)
	h.svc.Store.Create(ctx, Member{Email: "lapsed@example.com", Level: "vip", MailPosts: true,
		LicenseVersion: termsV1, LicenseAnswer: LicenseAccepted}, now)
	h.svc.Store.SetBilling(ctx, "payer@example.com", Billing{Provider: "stripe", Customer: "cus_p", Subscription: "sub_p",
		Status: "active", Level: "vip", PaidThrough: now.AddDate(0, 0, 10)})
	h.svc.Store.SetBilling(ctx, "lapsed@example.com", Billing{Provider: "stripe", Customer: "cus_l", Status: "canceled"})
	prog, dir := fakeSendmail(t)
	cfg := Mail{From: "Harbour Notes <news@site.test>", Sendmail: prog}
	MailPublished(ctx, h.svc.Store, h.content, site, cfg, sendmailFor(t, cfg), GraceOf(nil), "gold:pay",
		Published{Slug: "gold", Title: "Gold", Reach: []string{"vip"}}, now)
	got := strings.Join(sent(t, dir), " ")
	if !strings.Contains(got, "payer@example.com") || strings.Contains(got, "lapsed@example.com") {
		t.Errorf("mailed: %s", got)
	}
}

// A customer Stripe no longer has (deleted there, or a sandbox's after
// the key became a live one): paying makes a new one, once; the portal
// forgets it.
func TestCustomerGone(t *testing.T) {
	h, f := payHarness(t)
	ctx := context.Background()
	h.member("a", "ann@example.com", "basic")
	h.member("b", "bob@example.com", "basic")
	for _, e := range []string{"ann@example.com", "bob@example.com"} {
		h.svc.Store.SetBilling(ctx, e, Billing{Provider: "stripe", Customer: "cus_sandbox_" + e[:3]})
	}
	f.mu.Lock()
	f.gone["cus_sandbox_bob"] = true
	f.mu.Unlock()
	var logs []string
	h.svc.Log = log.New(logWriter(func(l string) { logs = append(logs, l) }), "", 0)

	res := h.req("POST", "/membership/api/pay", "a", map[string]any{"level": "vip"}, nil)
	body := readAll(res)
	ann := mustGet(t, h.svc, "ann@example.com")
	if res.StatusCode != 200 || !strings.Contains(body, "checkout.stripe.test") || ann.Billing.Customer == "cus_sandbox_ann" ||
		len(f.customers) != 1 {
		t.Errorf("pay: %d %s, customer %q, %d made", res.StatusCode, body, ann.Billing.Customer, len(f.customers))
	}
	if !strings.Contains(strings.Join(logs, "\n"), "no longer has ann@example.com's customer cus_sandbox_ann") {
		t.Errorf("not logged: %q", logs)
	}
	f.mu.Lock()
	var key string
	for k := range f.idem {
		key = k
	}
	f.mu.Unlock()
	if !strings.HasSuffix(key, "-after-cus_sandbox_ann") {
		t.Errorf("idempotency key %q", key)
	}

	res = h.req("POST", "/membership/api/pay/portal", "b", map[string]any{}, nil)
	if body := readAll(res); res.StatusCode != 409 || mustGet(t, h.svc, "bob@example.com").Billing.Customer != "" {
		t.Errorf("portal: %d %s", res.StatusCode, body)
	}
}
