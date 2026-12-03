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

// Mail providers (populi(8), MAIL).  A provider delivers the
// message populi built (the whole of it: its headers, its
// unsubscribe link) to one recipient.  One that also keeps a record of
// what became of the mail (bounces, spam complaints) is an EventSource
// as well, which the service reads on a timer.  Providers are compiled
// in and chosen by mail.provider in the configuration: a new one is a
// file that registers itself, its tests and its documentation.

// Outgoing is one message to one recipient.
type Outgoing struct {
	// To is the recipient's address.
	To string
	// Envelope is the envelope sender, where bounces go: the bounce
	// address with the message's token when the configuration has one
	// (VERP), else the sender's address.
	Envelope string
	// Token identifies the message in the queue, and in its bounces.
	Token string
	// Message is the message, headers and body, with CRLF line ends.
	Message []byte
}

// Provider delivers messages.
type Provider interface {
	// Name is the provider's name, as mail.provider says it.
	Name() string
	// Send delivers one message, and answers the provider's id for it
	// ("" when it has none).  An error is permanent unless it is a
	// TemporaryError: then sending again later may work.
	Send(ctx context.Context, m Outgoing) (string, error)
}

// MailEvent is what became of a message, as a provider reports it.
type MailEvent struct {
	// ID is the provider's id of the event, so one read twice is kept
	// once.
	ID    string
	At    time.Time
	Email string
	// Token is the message's token, when the provider gives it back.
	Token string
	// Kind is BounceHard, BounceSoft or BounceComplaint.
	Kind   string
	Detail string
}

// EventSource is a provider that reports bounces and complaints.
type EventSource interface {
	// Events answers what happened after cursor ("" for the start of
	// what the provider keeps), and the cursor to give next time.
	Events(ctx context.Context, cursor string) ([]MailEvent, string, error)
}

// Unsuppressor is a provider with lists of its own that stop mail to an
// address (its bounces, complaints, unsubscribes): a member who turns
// mail on again is taken off them.
type Unsuppressor interface {
	Unsuppress(ctx context.Context, email string) error
}

// The kinds of bounce.
const (
	BounceHard      = "hard"
	BounceSoft      = "soft"
	BounceComplaint = "complaint"
)

// TemporaryError is a failure that may pass: the message is sent again
// later.
type TemporaryError struct{ Err error }

func (e TemporaryError) Error() string { return e.Err.Error() }
func (e TemporaryError) Unwrap() error { return e.Err }

// IsTemporary reports whether err is a TemporaryError.
func IsTemporary(err error) bool {
	var t TemporaryError
	return errors.As(err, &t)
}

// providers are the compiled-in providers, by name.
var providers = map[string]func(Mail) (Provider, error){}

// registerProvider adds a provider; called from its file's init.
func registerProvider(name string, make func(Mail) (Provider, error)) {
	providers[name] = make
}

// ProviderNames answers the names of the compiled-in providers, sorted.
func ProviderNames() []string {
	out := make([]string, 0, len(providers))
	for n := range providers {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// NewProvider makes the provider the configuration names.
func NewProvider(m Mail) (Provider, error) {
	make, ok := providers[m.ProviderName()]
	if !ok {
		return nil, fmt.Errorf("mail.provider: %q is not one of %s", m.Provider, strings.Join(ProviderNames(), ", "))
	}
	return make(m)
}
