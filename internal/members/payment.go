// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/obtusenet/populi/internal/content"
)

// Payment (populi(7), PAYMENT): a member pays for a paid level through
// a provider, which hosts the payment page and the page where the
// subscription is managed; populi keeps what the provider says of it
// and computes the member's level from that.  The prices are the
// provider's: populi knows only which price is which level.

// Payment is populi.yaml's payment section: the provider and how its
// word is read.  Not given: populi takes no payments.
type Payment struct {
	// Provider is the payment provider: stripe.
	Provider string `yaml:"provider"`
	// Grace is how long after the end of the period paid for a member
	// whose renewal failed keeps the paid level, while the provider
	// tries again; 72h when not given.
	Grace *time.Duration `yaml:"grace,omitempty"`
	// Poll is how often the provider's events are read; 5m when not
	// given.
	Poll time.Duration `yaml:"poll,omitempty"`
	// Stripe is the stripe provider's settings.
	Stripe *Stripe `yaml:"stripe,omitempty"`
}

// Stripe is the settings of the stripe payment provider.
type Stripe struct {
	// KeyFile holds a Stripe API key: a restricted key (rk_test_... or
	// rk_live_...) with only the permissions populi needs (populi(8)).
	// A file others can read is refused.
	KeyFile string `yaml:"key_file"`
}

// The payment providers populi knows.
var paymentProviders = []string{"stripe"}

const (
	defaultGrace = 72 * time.Hour
	defaultPoll  = 5 * time.Minute
	// The poll is kept well inside the 30 days Stripe keeps events.
	minPoll = time.Minute
	maxPoll = 24 * time.Hour
)

// GraceFor is how long a failed renewal keeps the paid level.
func (p *Payment) GraceFor() time.Duration {
	if p.Grace == nil {
		return defaultGrace
	}
	return *p.Grace
}

// PollEvery is how often the provider's events are read.
func (p *Payment) PollEvery() time.Duration {
	if p.Poll == 0 {
		return defaultPoll
	}
	return p.Poll
}

// check validates the payment section.
func (p *Payment) check() error {
	if p == nil {
		return nil
	}
	known := false
	for _, n := range paymentProviders {
		known = known || p.Provider == n
	}
	if !known {
		return fmt.Errorf("payment.provider: %q is not one of %s", p.Provider, strings.Join(paymentProviders, ", "))
	}
	if p.Grace != nil && *p.Grace < 0 {
		return errors.New("payment.grace cannot be negative")
	}
	if p.Poll != 0 && (p.Poll < minPoll || p.Poll > maxPoll) {
		return fmt.Errorf("payment.poll: %s is not between %s and %s", p.Poll, minPoll, maxPoll)
	}
	if p.Provider == "stripe" && (p.Stripe == nil || p.Stripe.KeyFile == "") {
		return errors.New("payment.stripe.key_file is required: a Stripe restricted key (populi(8), PAYMENT)")
	}
	return nil
}

// StripeKey is a Stripe API key read from its file, and what kind it
// is.
type StripeKey struct {
	Key string
	// Live is true for a live mode key, false for a sandbox's (test).
	Live bool
	// Restricted is true for a restricted key (rk_), false for a
	// secret key (sk_), which can do anything in the account.
	Restricted bool
}

// Mode is "live" or "test".
func (k StripeKey) Mode() string {
	if k.Live {
		return "live"
	}
	return "test"
}

// Key reads the stripe provider's key, refusing a file others can
// read, and a key that is not a secret or restricted one: a
// publishable key (pk_) is for browsers and can do nothing populi
// needs.
func (s *Stripe) Key() (StripeKey, error) {
	key, err := content.ReadKeyFile("payment.stripe.key_file", s.KeyFile)
	if err != nil {
		return StripeKey{}, err
	}
	var k StripeKey
	k.Key = key
	switch {
	case strings.HasPrefix(key, "rk_test_"):
		k.Restricted = true
	case strings.HasPrefix(key, "rk_live_"):
		k.Restricted, k.Live = true, true
	case strings.HasPrefix(key, "sk_test_"):
	case strings.HasPrefix(key, "sk_live_"):
		k.Live = true
	case strings.HasPrefix(key, "pk_"):
		return StripeKey{}, fmt.Errorf("payment.stripe.key_file %s holds a publishable key (pk_): populi needs a restricted key (rk_)", s.KeyFile)
	default:
		return StripeKey{}, fmt.Errorf("payment.stripe.key_file %s does not hold a Stripe key (rk_test_..., rk_live_...)", s.KeyFile)
	}
	return k, nil
}

// PaymentWarnings are what is odd, not wrong, in the payment settings
// and the site's paid levels together: said by check and when the
// service starts.
func PaymentWarnings(p *Payment, key StripeKey, site Site) []string {
	var paid []string
	for _, l := range site.Access {
		if l.Paid {
			paid = append(paid, l.Name)
		}
	}
	var w []string
	switch {
	case p == nil && len(paid) > 0:
		w = append(w, fmt.Sprintf("the levels %s are paid, but populi.yaml has no payment: nobody can pay for them", strings.Join(paid, ", ")))
	case p != nil && site.MembershipOn() && len(paid) == 0:
		w = append(w, "populi.yaml has a payment provider, but no level in membership.yaml is paid")
	}
	if len(paid) > 0 && site.MembershipOn() && site.Membership.Free == "" {
		w = append(w, "membership.yaml names no free level: a member who has not paid, or whose subscription ended, reads no members' pages")
	}
	if p != nil && p.Provider == "stripe" && key.Key != "" && !key.Restricted {
		w = append(w, "payment.stripe.key_file holds a secret key (sk_), which can do anything in the Stripe account: use a restricted key (rk_) with only what populi needs (populi(8), PAYMENT)")
	}
	return w
}
