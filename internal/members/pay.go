// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The pages' payment API (populi(8), PAYMENT): the prices, starting a
// payment, the member's return from it, and the provider's page where a
// subscription is managed.  The provider's pages do the rest.

// pricesFor is how long the provider's prices are kept before they are
// asked for again: a subscribe page is not a call to the provider each.
const pricesFor = 5 * time.Minute

// paidLevels are the names of the site's paid levels.
func paidLevels(site Site) []string {
	var out []string
	for _, l := range site.Access {
		if l.Paid {
			out = append(out, l.Name)
		}
	}
	return out
}

// prices answers the paid levels' prices, kept for pricesFor.
func (s *Service) prices(ctx context.Context, site Site) (map[string]Price, error) {
	levels := paidLevels(site)
	want := strings.Join(levels, ",")
	s.mu.Lock()
	if s.priceCache != nil && s.priceLevels == want && s.now().Sub(s.priceAt) < pricesFor {
		p := s.priceCache
		s.mu.Unlock()
		return p, nil
	}
	s.mu.Unlock()
	p, err := s.PayProvider.Prices(ctx, levels)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.priceCache, s.priceLevels, s.priceAt = p, want, s.now()
	s.mu.Unlock()
	return p, nil
}

// payErr answers a provider's failure: 503 for one that may pass, 502
// otherwise, the detail in the log and not to the reader.
func (s *Service) payErr(w http.ResponseWriter, what string, err error) {
	s.logf("populi: payment: %s: %v", what, err)
	if IsTemporary(err) {
		writeErr(w, http.StatusServiceUnavailable, "the payment provider cannot answer now; try again in a while")
		return
	}
	writeErr(w, http.StatusBadGateway, "the payment provider refused; the site's administrator can see why")
}

// pageURL is the full address of one of the site's pages.
func pageURL(site Site, slug string) string {
	return strings.TrimRight(site.BaseURL, "/") + "/" + slug + ".html"
}

type priceOut struct {
	Level    string `json:"level"`
	Label    string `json:"label"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	Interval string `json:"interval"`
	// Description is the provider's of what is sold, empty when none.
	Description string `json:"description,omitempty"`
}

// handlePrices answers the paid levels' prices, for the subscribe page:
// the provider's, as it says them now.  A paid level with no price is
// left out; without a payment provider the list is empty.
func (s *Service) handlePrices(w http.ResponseWriter, r *http.Request, site Site) {
	out := map[string]any{"provider": "", "prices": []priceOut{}}
	if s.PayProvider == nil {
		writeJSON(w, http.StatusOK, out)
		return
	}
	prices, err := s.prices(r.Context(), site)
	if err != nil {
		s.payErr(w, "prices", err)
		return
	}
	list := []priceOut{}
	for _, l := range site.Access {
		if p, ok := prices[l.Name]; ok && l.Paid {
			list = append(list, priceOut{l.Name, l.Label, p.Amount, p.Currency, p.Interval, p.Description})
		}
	}
	out["provider"], out["prices"] = s.PayProvider.Name(), list
	writeJSON(w, http.StatusOK, out)
}

// payMember is the signed-in member who may pay: active, on a site
// that takes payments.
func (s *Service) payMember(w http.ResponseWriter, r *http.Request) (Member, bool) {
	if s.PayProvider == nil {
		writeErr(w, http.StatusNotFound, "this site takes no payments")
		return Member{}, false
	}
	email, ok := s.session(w, r)
	if !ok {
		return Member{}, false
	}
	m, err := s.Store.Get(r.Context(), email)
	switch {
	case errors.Is(err, ErrNoMember):
		writeErr(w, http.StatusForbidden, "become a member first")
		return m, false
	case err != nil:
		s.logf("populi: database: %v", err)
		writeErr(w, http.StatusServiceUnavailable, "the member database cannot answer now")
		return m, false
	case m.State != StateActive:
		writeErr(w, http.StatusForbidden, "this account has asked to be deleted")
		return m, false
	}
	return m, true
}

// handlePay starts a payment for a paid level: the member's customer at
// the provider, made the first time, and the provider's page to send
// them to.  A member with a subscription changes it on the provider's
// page instead (409, with portal: true).
func (s *Service) handlePay(w http.ResponseWriter, r *http.Request, site Site) {
	m, ok := s.payMember(w, r)
	if !ok {
		return
	}
	var in struct {
		Level string `json:"level"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	l, ok := site.Level(in.Level)
	if !ok || !l.Paid {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("%q is not a paid level of this site", in.Level))
		return
	}
	if m.Billing.Subscription != "" {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "you have a subscription: change it on the payment provider's page", "portal": true})
		return
	}
	ctx := r.Context()
	prices, err := s.prices(ctx, site)
	if err != nil {
		s.payErr(w, "prices", err)
		return
	}
	price, ok := prices[l.Name]
	if !ok {
		s.logf("populi: payment: the paid level %s has no price at %s", l.Name, s.PayProvider.Name())
		writeErr(w, http.StatusServiceUnavailable, "this level cannot be paid for yet; the site's administrator can see why")
		return
	}
	b := m.Billing
	// newCustomer makes the member's customer at the provider, once per
	// member record: the key makes a retry of this request make no
	// second one (after one the provider lost, the key names it).
	newCustomer := func(after string) bool {
		key := "populi-customer-" + strconv.FormatInt(m.ID, 10) + "-" + strconv.FormatInt(m.CreatedAt.Unix(), 10)
		if after != "" {
			key += "-after-" + after
		}
		cus, err := s.PayProvider.NewCustomer(ctx, m.Email, m.Name, key)
		if err != nil {
			s.payErr(w, "a customer for "+m.Email, err)
			return false
		}
		b = Billing{Provider: s.PayProvider.Name(), Customer: cus}
		if err := s.Store.SetBilling(ctx, m.Email, b); err != nil {
			s.logf("populi: database: %v", err)
			writeErr(w, http.StatusServiceUnavailable, "the member database cannot answer now")
			return false
		}
		return true
	}
	fresh := b.Customer == "" || b.Provider != s.PayProvider.Name()
	if fresh && !newCustomer("") {
		return
	}
	checkout := func() (string, error) {
		return s.PayProvider.Checkout(ctx, CheckoutRequest{
			Customer: b.Customer, Member: m.Email, Price: price.ID,
			SuccessURL: pageURL(site, site.Membership.Manage) + "?paid={CHECKOUT_SESSION_ID}",
			CancelURL:  pageURL(site, site.Membership.Subscribe),
		})
	}
	u, err := checkout()
	if errors.Is(err, ErrNoCustomer) && !fresh {
		s.logf("populi: payment: %s no longer has %s's customer %s; making a new one", s.PayProvider.Name(), m.Email, b.Customer)
		if !newCustomer(b.Customer) {
			return
		}
		u, err = checkout()
	}
	if err != nil {
		s.payErr(w, "checkout for "+m.Email, err)
		return
	}
	s.logf("populi: %s is paying for %s", m.Email, l.Name)
	writeJSON(w, http.StatusOK, map[string]any{"url": u})
}

// handlePayDone takes the member back from the provider's page: the
// payment is asked of the provider, never taken from the address, and
// must be this member's.  Their subscription is then read and kept, so
// the level opens at once.
func (s *Service) handlePayDone(w http.ResponseWriter, r *http.Request, site Site) {
	m, ok := s.payMember(w, r)
	if !ok {
		return
	}
	var in struct {
		Session string `json:"session"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	ctx := r.Context()
	res, err := s.PayProvider.CheckoutResult(ctx, in.Session)
	if err != nil {
		s.payErr(w, "the payment of "+m.Email, err)
		return
	}
	if res.Member != m.Email || res.Customer == "" || res.Customer != m.Billing.Customer {
		s.logf("populi: payment: %s brought back a payment that is not theirs (%s)", m.Email, in.Session)
		writeErr(w, http.StatusForbidden, "that payment is not this account's")
		return
	}
	if !res.Complete {
		writeErr(w, http.StatusConflict, "the payment is not complete")
		return
	}
	if err := s.refreshBilling(ctx, site, m); err != nil {
		s.payErr(w, "the subscription of "+m.Email, err)
		return
	}
	m, err = s.Store.Get(ctx, m.Email)
	if err != nil {
		s.logf("populi: database: %v", err)
		writeErr(w, http.StatusServiceUnavailable, "the member database cannot answer now")
		return
	}
	level := site.LevelOf(m, s.now(), GraceOf(s.Payment))
	s.logf("populi: %s paid: %s %s, level %s", m.Email, m.Billing.Status, m.Billing.Level, level)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "level": level})
}

// refreshBilling reads what the provider says of the member's
// subscription and keeps it.  A current subscription to a paid level
// is the member's choice of level as well: paying for a level from
// the account page chooses it, as signing up for it does, so the
// panel shows it and, once the subscription ends, the member is
// offered it again.
func (s *Service) refreshBilling(ctx context.Context, site Site, m Member) error {
	prices, err := s.prices(ctx, site)
	if err != nil {
		return err
	}
	b, err := s.PayProvider.Billing(ctx, m.Billing.Customer, LevelProducts(prices))
	if err != nil {
		return err
	}
	if err := s.Store.SetBilling(ctx, m.Email, b); err != nil {
		return err
	}
	l, ok := site.Level(b.Level)
	if !ok || !l.Paid || m.State != StateActive || m.Level == l.Name ||
		!billingCurrent(b, s.now(), GraceOf(s.Payment)) {
		return nil
	}
	if err := s.Store.SetLevel(ctx, m.Email, l.Name); err != nil {
		return err
	}
	s.logf("populi: payment: %s chose %s by paying for it (was %s)", m.Email, l.Name, orNone(m.Level))
	return nil
}

// handlePortal answers the provider's page where the member changes
// level or card, or cancels, which sends them back to their page.
func (s *Service) handlePortal(w http.ResponseWriter, r *http.Request, site Site) {
	m, ok := s.payMember(w, r)
	if !ok {
		return
	}
	if m.Billing.Customer == "" || m.Billing.Provider != s.PayProvider.Name() {
		writeErr(w, http.StatusConflict, "you have not paid for a level here")
		return
	}
	u, err := s.PayProvider.PortalURL(r.Context(), m.Billing.Customer, pageURL(site, site.Membership.Manage))
	if errors.Is(err, ErrNoCustomer) {
		// Lost at the provider: forgotten here, and made again when
		// the member next pays.
		s.logf("populi: payment: %s no longer has %s's customer %s", s.PayProvider.Name(), m.Email, m.Billing.Customer)
		if err := s.Store.SetBilling(r.Context(), m.Email, Billing{}); err != nil {
			s.logf("populi: database: %v", err)
		}
		writeErr(w, http.StatusConflict, "you have not paid for a level here")
		return
	}
	if err != nil {
		s.payErr(w, "the portal for "+m.Email, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"url": u})
}

// cancelBilling ends a member's subscription at once, when they leave:
// asked to be deleted, or removed.  A failure is logged; the poller
// tries again (a member who is not active keeps no subscription).
func (s *Service) cancelBilling(ctx context.Context, m Member) {
	if s.PayProvider == nil || m.Billing.Subscription == "" || m.Billing.Provider != s.PayProvider.Name() {
		return
	}
	if err := s.PayProvider.Cancel(ctx, m.Billing.Subscription); err != nil {
		s.logf("populi: payment: cancelling the subscription of %s: %v", m.Email, err)
		return
	}
	s.logf("populi: payment: cancelled the subscription of %s", m.Email)
	b := m.Billing
	b.Subscription, b.Status, b.Level, b.PaidThrough = "", "canceled", "", time.Time{}
	if err := s.Store.SetBilling(ctx, m.Email, b); err != nil && !errors.Is(err, ErrNoMember) {
		s.logf("populi: database: %v", err)
	}
}
