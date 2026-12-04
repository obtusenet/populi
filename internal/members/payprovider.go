// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Payment providers (populi(8), PAYMENT).  A provider hosts the page
// where a member pays and the page where they manage the subscription;
// populi starts the one, sends the member to the other, and reads what
// the provider says of each member's subscription.  Every provider is
// used the same way, so that Stripe, and later PayPal or Square, look
// alike to populi and to the member.  Providers are compiled in, chosen
// by payment.provider, as mail providers are.

// Price is a paid level's price, as the provider has it.  populi keeps
// none: it asks.
type Price struct {
	// Level is the level the price is for (Stripe: its lookup key).
	Level string
	// ID is the provider's id of the price; Product that of what is
	// sold, one per level, from which a subscription's level is told.
	ID      string
	Product string
	// Amount is in the currency's smallest unit (cents).
	Amount   int64
	Currency string
	// Interval is how often it is charged: month.
	Interval string
	// Description is what the provider says of what is sold (Stripe:
	// the product's description), for the pages; may be empty.
	Description string
}

// CheckoutRequest starts a payment: the member's customer, the price,
// and where the provider sends the member back to.
type CheckoutRequest struct {
	Customer string
	// Member is the member's address, given back by CheckoutResult.
	Member string
	Price  string
	// SuccessURL is where the member comes back to once paid; it holds
	// {CHECKOUT_SESSION_ID}, which the provider fills in.  CancelURL is
	// where they come back to when they did not pay.
	SuccessURL string
	CancelURL  string
}

// CheckoutResult is what the provider says of a started payment.
type CheckoutResult struct {
	Customer string
	Member   string
	// Complete is true once the member paid and the subscription
	// exists.
	Complete bool
}

// PayEvent is a change at the provider: read only as "this customer's
// subscription changed", after which populi asks for it again.
type PayEvent struct {
	ID       string
	Type     string
	At       time.Time
	Customer string
}

// ErrNoCustomer says the provider does not know the member's customer:
// it was deleted there, or it is a sandbox's and the key is now a live
// one.  populi then makes the member a new one.
var ErrNoCustomer = errors.New("payment: the provider has no such customer")

// ErrCursorGone says the provider no longer has the event populi read
// last (Stripe keeps 30 days): every member's subscription is read
// again, and reading starts over from the newest event.
var ErrCursorGone = errors.New("payment: the last event read is no longer kept by the provider")

// PayProvider is a payment provider.  An error that may pass (the
// provider unreachable, a rate limit, its own failure) is a
// TemporaryError.
type PayProvider interface {
	// Name is the provider's name, as payment.provider says it.
	Name() string
	// CustomerURL is the address of the customer on the provider's own
	// site, for the administrator; "" when there is none.
	CustomerURL(customer string) string
	// Prices answers the prices of those levels that have one, by
	// level.
	Prices(ctx context.Context, levels []string) (map[string]Price, error)
	// NewCustomer makes the member's customer at the provider and
	// answers its id.  key makes a retry of the same request make no
	// second customer.
	NewCustomer(ctx context.Context, email, name, key string) (string, error)
	// Checkout starts a payment and answers the address of the
	// provider's page the member is sent to.
	Checkout(ctx context.Context, r CheckoutRequest) (string, error)
	// CheckoutResult answers what became of a payment started with
	// Checkout, by the id the provider gave the member back with.
	CheckoutResult(ctx context.Context, id string) (CheckoutResult, error)
	// Billing answers what the provider says of the customer's
	// subscription; products gives each paid level's product, from
	// which the level is told.
	Billing(ctx context.Context, customer string, products map[string]string) (Billing, error)
	// PortalURL answers the address of the provider's page where the
	// customer manages the subscription, which sends them back to
	// returnURL.
	PortalURL(ctx context.Context, customer, returnURL string) (string, error)
	// Cancel ends a subscription at once.  One already ended is not an
	// error.
	Cancel(ctx context.Context, subscription string) error
	// Events answers the changes after cursor, oldest first, and the
	// cursor to read from next time.  With no cursor it answers none,
	// and the newest event's as the cursor.
	Events(ctx context.Context, cursor string) ([]PayEvent, string, error)
}

var payProviders = map[string]func(*Payment) (PayProvider, error){}

func registerPayProvider(name string, f func(*Payment) (PayProvider, error)) { payProviders[name] = f }

// PayProviderNames are the payment providers populi has.
func PayProviderNames() []string {
	names := make([]string, 0, len(payProviders))
	for n := range payProviders {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// NewPayProvider makes the provider the payment section names; nil for
// no payment section.
func NewPayProvider(p *Payment) (PayProvider, error) {
	if p == nil {
		return nil, nil
	}
	f, ok := payProviders[p.Provider]
	if !ok {
		return nil, fmt.Errorf("payment.provider: %q is not one of %s", p.Provider, strings.Join(PayProviderNames(), ", "))
	}
	return f(p)
}

// LevelProducts answers each paid level's product, from the prices.
func LevelProducts(prices map[string]Price) map[string]string {
	m := make(map[string]string, len(prices))
	for level, p := range prices {
		m[level] = p.Product
	}
	return m
}
