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

const baseConfig = "listen: 127.0.0.1:1\ncontent: c\ndatabase: m.db\n" +
	"signet:\n  validate_url: http://x/v\n  api_key_file: key\n  cookie: c\n"

func loadConfigText(t *testing.T, text string) (Config, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "populi.yaml")
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return LoadConfig(p)
}

// The payment section: defaults, the key file taken from the
// configuration's directory, and what is refused.
func TestPaymentConfig(t *testing.T) {
	c, err := loadConfigText(t, baseConfig)
	if err != nil || c.Payment != nil {
		t.Fatalf("without payment: %+v %v", c.Payment, err)
	}
	c, err = loadConfigText(t, baseConfig+"payment:\n  provider: stripe\n  stripe:\n    key_file: stripe.key\n")
	if err != nil {
		t.Fatal(err)
	}
	p := c.Payment
	if p.GraceFor() != 72*time.Hour || p.PollEvery() != 5*time.Minute ||
		!filepath.IsAbs(p.Stripe.KeyFile) || filepath.Base(p.Stripe.KeyFile) != "stripe.key" {
		t.Errorf("defaults: grace %s poll %s key %s", p.GraceFor(), p.PollEvery(), p.Stripe.KeyFile)
	}
	c, err = loadConfigText(t, baseConfig+"payment:\n  provider: stripe\n  grace: 0s\n  poll: 1h\n  stripe: {key_file: /k}\n")
	if err != nil || c.Payment.GraceFor() != 0 || c.Payment.PollEvery() != time.Hour {
		t.Errorf("given: %+v %v", c.Payment, err)
	}
	for text, want := range map[string]string{
		"payment:\n  provider: paypal\n  stripe: {key_file: /k}\n":                     `"paypal" is not one of stripe`,
		"payment:\n  stripe: {key_file: /k}\n":                                         `"" is not one of stripe`,
		"payment:\n  provider: stripe\n":                                               "payment.stripe.key_file is required",
		"payment:\n  provider: stripe\n  grace: -1h\n  stripe: {key_file: /k}\n":       "grace cannot be negative",
		"payment:\n  provider: stripe\n  poll: 10s\n  stripe: {key_file: /k}\n":        "payment.poll: 10s is not between",
		"payment:\n  provider: stripe\n  poll: 48h\n  stripe: {key_file: /k}\n":        "payment.poll: 48h0m0s is not between",
		"payment:\n  provider: stripe\n  prices: {vip: x}\n  stripe: {key_file: /k}\n": "field prices not found",
		"payment:\n  provider: stripe\n  stripe: {key_file: /k, key: x}\n":             "field key not found",
	} {
		if _, err := loadConfigText(t, baseConfig+text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", text, err, want)
		}
	}
}

// The key file: who may read it, and which keys are taken.
func TestStripeKey(t *testing.T) {
	dir := t.TempDir()
	write := func(key string, mode os.FileMode) *Stripe {
		p := filepath.Join(dir, "stripe.key")
		os.Remove(p)
		if err := os.WriteFile(p, []byte(key+"\n"), mode); err != nil {
			t.Fatal(err)
		}
		os.Chmod(p, mode)
		return &Stripe{KeyFile: p}
	}
	for key, want := range map[string]StripeKey{
		"rk_test_abc": {Key: "rk_test_abc", Restricted: true},
		"rk_live_abc": {Key: "rk_live_abc", Restricted: true, Live: true},
		"sk_test_abc": {Key: "sk_test_abc"},
		"sk_live_abc": {Key: "sk_live_abc", Live: true},
	} {
		got, err := write(key, 0o640).Key()
		if err != nil || got != want {
			t.Errorf("%s: %+v %v", key, got, err)
		}
	}
	if k, _ := write("rk_live_x", 0o600).Key(); k.Mode() != "live" {
		t.Errorf("mode %s", k.Mode())
	}
	for key, want := range map[string]string{
		"pk_test_abc": "publishable key",
		"whsec_abc":   "does not hold a Stripe key",
		"":            "is empty",
	} {
		if _, err := write(key, 0o640).Key(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", key, err, want)
		}
	}
	if _, err := write("rk_test_abc", 0o644).Key(); err == nil || !strings.Contains(err.Error(), "can be read by anybody") {
		t.Errorf("a key others can read: %v", err)
	}
	// The key is never in an error.
	if _, err := write("pk_test_secretish", 0o640).Key(); err == nil || strings.Contains(err.Error(), "secretish") {
		t.Errorf("the key in the error: %v", err)
	}
}

// membership.yaml's free level names an unpaid level.
func TestFreeLevel(t *testing.T) {
	load := func(extra string) (Site, error) {
		dir := t.TempDir()
		for p, body := range map[string]string{
			"site.yaml":                     testSite,
			"addons/populi/addon.yaml":      testAddon,
			"addons/populi/" + SettingsFile: testSettings + extra,
			"pages/terms.md":                license("2026-11-01T10:00:00Z"),
		} {
			p = filepath.Join(dir, p)
			os.MkdirAll(filepath.Dir(p), 0o755)
			os.WriteFile(p, []byte(body), 0o644)
		}
		return LoadSite(dir)
	}
	site, err := load("free: basic\n")
	if err != nil || site.Membership.Free != "basic" {
		t.Fatalf("free basic: %v", err)
	}
	for extra, want := range map[string]string{
		"free: gold\n": `free: "gold" is not a level`,
		"free: vip\n":  `free: "vip" is a paid level`,
	} {
		if _, err := load(extra); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", extra, err, want)
		}
	}
	// The warnings: paid levels with no payment and no free level; a
	// secret key.
	site, _ = load("")
	w := strings.Join(PaymentWarnings(nil, StripeKey{}, site), "\n")
	if !strings.Contains(w, "vip are paid, but populi.yaml has no payment") || !strings.Contains(w, "names no free level") {
		t.Errorf("warnings: %s", w)
	}
	site, _ = load("free: basic\n")
	p := &Payment{Provider: "stripe", Stripe: &Stripe{KeyFile: "/k"}}
	if w := PaymentWarnings(p, StripeKey{Key: "rk_test_x", Restricted: true}, site); len(w) != 0 {
		t.Errorf("all well: %v", w)
	}
	if w := PaymentWarnings(p, StripeKey{Key: "sk_test_x"}, site); len(w) != 1 || !strings.Contains(w[0], "secret key") {
		t.Errorf("a secret key: %v", w)
	}
	site.Access[1].Paid = false
	if w := PaymentWarnings(p, StripeKey{Key: "rk_test_x", Restricted: true}, site); len(w) != 1 || !strings.Contains(w[0], "no level in membership.yaml is paid") {
		t.Errorf("nothing to pay for: %v", w)
	}
}

// A database of schema 2 (0.1.0) is brought to 3: its members kept,
// with no billing and no grant.
func TestMigrateFrom2(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db", "members.db")
	if err := checkDir(path); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schema + migrations[0] + `;
		INSERT INTO members_schema (version) VALUES (2);
		INSERT INTO members (email, level, created_at, mail_posts, unsubscribe_key)
		VALUES ('old@example.com', 'vip', '2026-11-01T00:00:00Z', 1, 'k1');`); err != nil {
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
	if v != 3 || err != nil || m.Level != "vip" || m.Billing != (Billing{}) || m.Grant != (Grant{}) || !m.MailPosts {
		t.Errorf("version %d, member %+v, %v", v, m, err)
	}
}

// What the provider says of a member, and an administrator's grant, are
// kept and read back; a customer is one member's.
func TestBillingAndGrant(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "db", "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	s.Create(ctx, Member{Email: "a@x.test", Level: "basic"}, now)
	s.Create(ctx, Member{Email: "b@x.test", Level: "basic"}, now)
	b := Billing{Provider: "stripe", Customer: "cus_1", Subscription: "sub_1", Status: "active", Level: "vip",
		PaidThrough: now.AddDate(0, 1, 0)}
	if err := s.SetBilling(ctx, "A@x.test", b); err != nil {
		t.Fatal(err)
	}
	m, err := s.ByCustomer(ctx, "stripe", "cus_1")
	if err != nil || m.Email != "a@x.test" || m.Billing != b || m.Level != "basic" {
		t.Errorf("ByCustomer: %+v %v", m, err)
	}
	if _, err := s.ByCustomer(ctx, "stripe", "cus_2"); err != ErrNoMember {
		t.Errorf("no such customer: %v", err)
	}
	if _, err := s.ByCustomer(ctx, "", ""); err != ErrNoMember {
		t.Errorf("an empty customer: %v", err)
	}
	if err := s.SetBilling(ctx, "b@x.test", b); err == nil || !strings.Contains(err.Error(), "another member's") {
		t.Errorf("one customer, two members: %v", err)
	}
	// Two members with no customer are fine.
	if err := s.SetBilling(ctx, "b@x.test", Billing{}); err != nil {
		t.Errorf("no customer: %v", err)
	}
	// The subscription ended: the customer stays.
	b.Subscription, b.Status, b.Level, b.PaidThrough = "", "canceled", "", time.Time{}
	s.SetBilling(ctx, "a@x.test", b)
	if m, _ := s.Get(ctx, "a@x.test"); m.Billing != b {
		t.Errorf("ended: %+v", m.Billing)
	}
	if err := s.SetBilling(ctx, "nobody@x.test", b); err != ErrNoMember {
		t.Errorf("no member: %v", err)
	}

	if err := s.SetGrant(ctx, "b@x.test", "vip", "Admin@x.test", now); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Get(ctx, "b@x.test"); m.Grant != (Grant{Level: "vip", By: "admin@x.test", At: now}) {
		t.Errorf("grant: %+v", m.Grant)
	}
	s.SetGrant(ctx, "b@x.test", "", "", now)
	if m, _ := s.Get(ctx, "b@x.test"); m.Grant != (Grant{}) {
		t.Errorf("grant ended: %+v", m.Grant)
	}
}
