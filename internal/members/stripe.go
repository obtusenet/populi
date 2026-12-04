// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/obtusenet/populi/internal/version"
)

// The stripe payment provider (populi(8), PAYMENT): Stripe's API over
// plain HTTP, form-encoded, with the API version pinned.  A member pays
// on Stripe Checkout (a subscription to the level's monthly price) and
// manages the subscription on Stripe's customer portal (billing_portal
// in the API).  A level's price is the active monthly price whose
// lookup key is the level's name; a subscription's level is told from
// its price's product, so that a level's new price, the lookup key moved
// to it, leaves the members on the old one at their level.  Events are
// read from GET /v1/events; each is taken as "this customer's
// subscription changed", and the subscription is read again in the
// pinned version: Stripe renders an event in the version current when
// it was made, not the one asked for.

// StripeAPIVersion is the API version populi is written against.
const StripeAPIVersion = "2026-11-18.endive"

const stripeAPI = "https://api.stripe.com"

// stripeEventTypes are the events read: each says a customer's
// subscription, or the customer, may have changed.  Stripe takes up to
// 20.
var stripeEventTypes = []string{
	"checkout.session.completed",
	"customer.deleted",
	"customer.subscription.created",
	"customer.subscription.deleted",
	"customer.subscription.paused",
	"customer.subscription.pending_update_applied",
	"customer.subscription.pending_update_expired",
	"customer.subscription.resumed",
	"customer.subscription.updated",
	"invoice.paid",
	"invoice.payment_failed",
	"subscription_schedule.updated",
}

func init() {
	registerPayProvider("stripe", func(p *Payment) (PayProvider, error) {
		if err := p.check(); err != nil {
			return nil, err
		}
		k, err := p.Stripe.Key()
		if err != nil {
			return nil, err
		}
		return newStripe(k.Key, stripeAPI), nil
	})
}

type stripeProvider struct {
	key    string
	base   string
	client *http.Client
}

func newStripe(key, base string) *stripeProvider {
	return &stripeProvider{key: key, base: strings.TrimRight(base, "/"), client: &http.Client{Timeout: 30 * time.Second}}
}

func (*stripeProvider) Name() string { return "stripe" }

// stripeErr is Stripe's answer to a request it did not take.
type stripeErr struct {
	Status  int
	Type    string
	Code    string
	Param   string
	Message string
}

func (e *stripeErr) Error() string {
	s := fmt.Sprintf("stripe: %d", e.Status)
	if e.Code != "" {
		s += " " + e.Code
	}
	if e.Message != "" {
		s += ": " + oneLineOf(e.Message)
	}
	return s
}

func isStripeCode(err error, code string) bool {
	var e *stripeErr
	return errors.As(err, &e) && e.Code == code
}

// noCustomer turns Stripe's "no such customer" into ErrNoCustomer.
func noCustomer(err error, customer string) error {
	var e *stripeErr
	if errors.As(err, &e) && e.Code == "resource_missing" && (e.Param == "customer" || e.Param == "") {
		return fmt.Errorf("%w: %s (%v)", ErrNoCustomer, customer, err)
	}
	return err
}

// call makes a request and decodes the answer into out.  key, when not
// empty, is the Idempotency-Key of a POST.  Stripe unreachable, a rate
// limit (429) or Stripe's own failure (5xx) is a TemporaryError.
func (p *stripeProvider) call(ctx context.Context, method, path string, form url.Values, key string, out any) error {
	u := p.base + path
	var body io.Reader
	if method == http.MethodGet || method == http.MethodDelete {
		if len(form) > 0 {
			u += "?" + form.Encode()
		}
	} else {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.key)
	req.Header.Set("Stripe-Version", StripeAPIVersion)
	req.Header.Set("User-Agent", "populi/"+version.Version)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	res, err := p.client.Do(req)
	if err != nil {
		return TemporaryError{fmt.Errorf("stripe: %w", err)}
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return TemporaryError{fmt.Errorf("stripe: %w", err)}
	}
	if res.StatusCode/100 != 2 {
		var e struct {
			Error struct {
				Type    string `json:"type"`
				Code    string `json:"code"`
				Param   string `json:"param"`
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(b, &e)
		se := &stripeErr{Status: res.StatusCode, Type: e.Error.Type, Code: e.Error.Code, Param: e.Error.Param, Message: e.Error.Message}
		if se.Message == "" {
			se.Message = strings.TrimSpace(string(b))
		}
		if res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
			return TemporaryError{se}
		}
		return se
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("stripe: %s %s: the answer: %w", method, path, err)
	}
	return nil
}

// The parts of Stripe's objects populi reads.

type stripePrice struct {
	ID         string          `json:"id"`
	Active     bool            `json:"active"`
	LookupKey  string          `json:"lookup_key"`
	UnitAmount int64           `json:"unit_amount"`
	Currency   string          `json:"currency"`
	Product    json.RawMessage `json:"product"` // an id, or the product expanded
	Recurring  *struct {
		Interval      string `json:"interval"`
		IntervalCount int    `json:"interval_count"`
	} `json:"recurring"`
}

// product is the price's product's id, expanded or not, and its
// description when it was expanded.
func (p stripePrice) product() (id, description string) {
	if json.Unmarshal(p.Product, &id) == nil {
		return id, ""
	}
	var obj struct {
		ID          string `json:"id"`
		Description string `json:"description"`
	}
	_ = json.Unmarshal(p.Product, &obj)
	return obj.ID, obj.Description
}

// productID is the price's product's id, expanded or not.
func (p stripePrice) productID() string {
	id, _ := p.product()
	return id
}

type stripeSubscription struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Customer string `json:"customer"`
	Created  int64  `json:"created"`
	// CancelAt is when a cancelled subscription ends (flexible billing
	// says a cancel at the period's end this way);
	// CancelAtPeriodEnd the older way of saying it.
	CancelAt          int64 `json:"cancel_at"`
	CancelAtPeriodEnd bool  `json:"cancel_at_period_end"`
	Items             struct {
		Data []struct {
			Price            stripePrice `json:"price"`
			CurrentPeriodEnd int64       `json:"current_period_end"`
		} `json:"data"`
	} `json:"items"`
}

// Prices answers the active monthly price of each level that has one:
// the price whose lookup key is the level's name, with its product's
// description.
func (p *stripeProvider) Prices(ctx context.Context, levels []string) (map[string]Price, error) {
	out := map[string]Price{}
	// Stripe takes ten lookup keys a request.
	for i := 0; i < len(levels); i += 10 {
		form := url.Values{"active": {"true"}, "limit": {"100"}, "expand[]": {"data.product"}}
		for _, l := range levels[i:min(i+10, len(levels))] {
			form.Add("lookup_keys[]", l)
		}
		var list struct {
			Data []stripePrice `json:"data"`
		}
		if err := p.call(ctx, http.MethodGet, "/v1/prices", form, "", &list); err != nil {
			return nil, err
		}
		for _, sp := range list.Data {
			if !sp.Active || sp.LookupKey == "" || sp.Recurring == nil ||
				sp.Recurring.Interval != "month" || sp.Recurring.IntervalCount > 1 {
				continue
			}
			product, description := sp.product()
			out[sp.LookupKey] = Price{Level: sp.LookupKey, ID: sp.ID, Product: product,
				Amount: sp.UnitAmount, Currency: sp.Currency, Interval: sp.Recurring.Interval,
				Description: strings.TrimSpace(description)}
		}
	}
	return out, nil
}

func (p *stripeProvider) NewCustomer(ctx context.Context, email, name, key string) (string, error) {
	form := url.Values{"email": {email}, "metadata[populi_member]": {email}}
	if name != "" {
		form.Set("name", name)
	}
	var c struct {
		ID string `json:"id"`
	}
	if err := p.call(ctx, http.MethodPost, "/v1/customers", form, key, &c); err != nil {
		return "", err
	}
	return c.ID, nil
}

func (p *stripeProvider) Checkout(ctx context.Context, r CheckoutRequest) (string, error) {
	form := url.Values{
		"mode":                    {"subscription"},
		"customer":                {r.Customer},
		"client_reference_id":     {r.Member},
		"line_items[0][price]":    {r.Price},
		"line_items[0][quantity]": {"1"},
		"success_url":             {r.SuccessURL},
		"cancel_url":              {r.CancelURL},
		"metadata[populi_member]": {r.Member},
		"subscription_data[metadata][populi_member]": {r.Member},
	}
	var s struct {
		URL string `json:"url"`
	}
	if err := p.call(ctx, http.MethodPost, "/v1/checkout/sessions", form, "", &s); err != nil {
		return "", noCustomer(err, r.Customer)
	}
	if s.URL == "" {
		return "", errors.New("stripe: the checkout session has no address")
	}
	return s.URL, nil
}

func (p *stripeProvider) CheckoutResult(ctx context.Context, id string) (CheckoutResult, error) {
	if !validStripeID(id, "cs_") {
		return CheckoutResult{}, fmt.Errorf("stripe: %q is not a checkout session", id)
	}
	var s struct {
		Status            string `json:"status"`
		Customer          string `json:"customer"`
		ClientReferenceID string `json:"client_reference_id"`
		Subscription      string `json:"subscription"`
	}
	if err := p.call(ctx, http.MethodGet, "/v1/checkout/sessions/"+id, nil, "", &s); err != nil {
		return CheckoutResult{}, err
	}
	return CheckoutResult{Customer: s.Customer, Member: s.ClientReferenceID,
		Complete: s.Status == "complete" && s.Subscription != ""}, nil
}

// subscriptionRank orders a customer's subscriptions: the one that can
// give a level first, then those that may yet (a payment to make), then
// the ended ones.
func subscriptionRank(status string) int {
	switch status {
	case "active", "trialing", "past_due":
		return 0
	case "unpaid", "paused", "incomplete":
		return 1
	}
	return 2 // canceled, incomplete_expired
}

// Billing reads the customer's subscriptions and answers the one that
// counts: one that gives a level before one that does not, the newest
// among equals.  An ended one leaves no subscription id, and no level.
func (p *stripeProvider) Billing(ctx context.Context, customer string, products map[string]string) (Billing, error) {
	b := Billing{Provider: "stripe", Customer: customer}
	var list struct {
		Data []stripeSubscription `json:"data"`
	}
	form := url.Values{"customer": {customer}, "status": {"all"}, "limit": {"100"}}
	if err := p.call(ctx, http.MethodGet, "/v1/subscriptions", form, "", &list); err != nil {
		if isStripeCode(err, "resource_missing") {
			return b, nil
		}
		return b, err
	}
	var best *stripeSubscription
	for i := range list.Data {
		s := &list.Data[i]
		if best == nil || subscriptionRank(s.Status) < subscriptionRank(best.Status) ||
			(subscriptionRank(s.Status) == subscriptionRank(best.Status) && s.Created > best.Created) {
			best = s
		}
	}
	if best == nil {
		return b, nil
	}
	b.Status = best.Status
	if subscriptionRank(best.Status) == 2 {
		return b, nil
	}
	b.Subscription = best.ID
	byProduct := make(map[string]string, len(products))
	for level, prod := range products {
		byProduct[prod] = level
	}
	var end int64
	for _, it := range best.Items.Data {
		if l, ok := byProduct[it.Price.productID()]; ok && b.Level == "" {
			b.Level = l
		}
		end = max(end, it.CurrentPeriodEnd)
	}
	if end > 0 {
		b.PaidThrough = time.Unix(end, 0).UTC()
	}
	switch {
	case best.CancelAt > 0:
		b.Ends = time.Unix(best.CancelAt, 0).UTC()
	case best.CancelAtPeriodEnd:
		b.Ends = b.PaidThrough
	}
	return b, nil
}

// CustomerURL is the customer in Stripe's Dashboard, a sandbox's under
// test/.
func (p *stripeProvider) CustomerURL(customer string) string {
	if !validStripeID(customer, "cus_") {
		return ""
	}
	mode := "test/"
	if strings.Contains(p.key, "_live_") {
		mode = ""
	}
	return "https://dashboard.stripe.com/" + mode + "customers/" + customer
}

func (p *stripeProvider) PortalURL(ctx context.Context, customer, returnURL string) (string, error) {
	form := url.Values{"customer": {customer}, "return_url": {returnURL}}
	var s struct {
		URL string `json:"url"`
	}
	if err := p.call(ctx, http.MethodPost, "/v1/billing_portal/sessions", form, "", &s); err != nil {
		return "", noCustomer(err, customer)
	}
	if s.URL == "" {
		return "", errors.New("stripe: the portal session has no address")
	}
	return s.URL, nil
}

func (p *stripeProvider) Cancel(ctx context.Context, subscription string) error {
	if !validStripeID(subscription, "sub_") {
		return fmt.Errorf("stripe: %q is not a subscription", subscription)
	}
	err := p.call(ctx, http.MethodDelete, "/v1/subscriptions/"+subscription, nil, "", nil)
	if isStripeCode(err, "resource_missing") {
		return nil
	}
	return err
}

type stripeEvent struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Created int64  `json:"created"`
	Data    struct {
		Object struct {
			Object   string          `json:"object"`
			ID       string          `json:"id"`
			Customer json.RawMessage `json:"customer"`
		} `json:"object"`
	} `json:"data"`
}

// customer is the customer an event is about.
func (e stripeEvent) customer() string {
	o := e.Data.Object
	if o.Object == "customer" {
		return o.ID
	}
	var id string
	if json.Unmarshal(o.Customer, &id) == nil {
		return id
	}
	var obj struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(o.Customer, &obj)
	return obj.ID
}

// Events reads the events after cursor.  Stripe lists them newest
// first; ending_before a cursor answers the page of newer ones nearest
// it, so pages are read towards the newest, each turned oldest first.
func (p *stripeProvider) Events(ctx context.Context, cursor string) ([]PayEvent, string, error) {
	type page struct {
		Data    []stripeEvent `json:"data"`
		HasMore bool          `json:"has_more"`
	}
	form := func() url.Values {
		f := url.Values{"limit": {"100"}}
		for _, t := range stripeEventTypes {
			f.Add("types[]", t)
		}
		return f
	}
	if cursor == "" {
		f := form()
		f.Set("limit", "1")
		var pg page
		if err := p.call(ctx, http.MethodGet, "/v1/events", f, "", &pg); err != nil {
			return nil, "", err
		}
		if len(pg.Data) == 0 {
			return nil, "", nil
		}
		return nil, pg.Data[0].ID, nil
	}
	var out []PayEvent
	for {
		f := form()
		f.Set("ending_before", cursor)
		var pg page
		if err := p.call(ctx, http.MethodGet, "/v1/events", f, "", &pg); err != nil {
			if isStripeCode(err, "resource_missing") {
				return out, cursor, ErrCursorGone
			}
			return out, cursor, err
		}
		if len(pg.Data) == 0 {
			break
		}
		for i := len(pg.Data) - 1; i >= 0; i-- {
			e := pg.Data[i]
			out = append(out, PayEvent{ID: e.ID, Type: e.Type, At: time.Unix(e.Created, 0).UTC(), Customer: e.customer()})
		}
		cursor = pg.Data[0].ID
		if !pg.HasMore {
			break
		}
	}
	return out, cursor, nil
}

// validStripeID reports whether id is one of Stripe's ids with that
// prefix: letters, digits and underscores, so it can go in a path.
func validStripeID(id, prefix string) bool {
	if !strings.HasPrefix(id, prefix) || len(id) > 255 || len(id) == len(prefix) {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}
