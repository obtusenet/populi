// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Reading the payment provider's events (populi(8), PAYMENT).  An event
// is read only as "this customer's subscription changed": the
// subscription is then asked for again, in the API version populi pins,
// so an event missed, repeated or out of order does no harm.  Each event
// is kept once, for the record; the cursor moves only past events whose
// subscription was read.

// PayCursor answers the last provider event read, or "".
func (s *Store) PayCursor(ctx context.Context, provider string) (string, error) {
	var c string
	err := s.db.QueryRowContext(ctx, `SELECT cursor FROM pay_cursor WHERE provider = ?`, provider).Scan(&c)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("members: %w", err)
	}
	return c, nil
}

// SetPayCursor records the last provider event read.
func (s *Store) SetPayCursor(ctx context.Context, provider, cursor string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO pay_cursor (provider, cursor) VALUES (?, ?)
		ON CONFLICT (provider) DO UPDATE SET cursor = excluded.cursor`, provider, cursor)
	if err != nil {
		return fmt.Errorf("members: %w", err)
	}
	return nil
}

// RecordPayEvent keeps a provider's event, once: a second record of the
// same event is ignored.
func (s *Store) RecordPayEvent(ctx context.Context, provider string, ev PayEvent, email, detail string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO pay_events (provider, event_id, type, at, email, detail)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (provider, event_id) DO NOTHING`,
		provider, ev.ID, ev.Type, stamp(ev.At), NormalizeEmail(email), detail)
	if err != nil {
		return fmt.Errorf("members: %w", err)
	}
	return nil
}

// PayEventRecord is a kept provider event, as the administration shows
// it.
type PayEventRecord struct {
	At     time.Time
	ID     string
	Type   string
	Email  string
	Detail string
}

// PayEvents answers the latest limit provider events kept, newest first.
func (s *Store) PayEvents(ctx context.Context, limit int) ([]PayEventRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT at, event_id, type, email, detail FROM pay_events
		ORDER BY at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("members: %w", err)
	}
	defer rows.Close()
	var out []PayEventRecord
	for rows.Next() {
		var e PayEventRecord
		var at string
		if err := rows.Scan(&at, &e.ID, &e.Type, &e.Email, &e.Detail); err != nil {
			return nil, fmt.Errorf("members: %w", err)
		}
		e.At = parseTime(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// RunPayment reads the provider's events every payment.poll, until ctx
// is done.
func (s *Service) RunPayment(ctx context.Context) {
	if s.PayProvider == nil {
		return
	}
	t := time.NewTicker(s.Payment.PollEvery())
	defer t.Stop()
	for {
		if err := s.PollPayments(ctx); err != nil {
			s.logf("populi: payment: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// PollPayments is one read of the provider's events: each customer
// named is read again.  With no cursor yet, or one the provider no
// longer keeps, reading starts from the newest event and every member's
// subscription is read (SyncPayments), so nothing between is lost.
// Members no longer active keep no subscription: one left (its cancel
// failed when they left) is cancelled again.
func (s *Service) PollPayments(ctx context.Context) error {
	if s.PayProvider == nil {
		return nil
	}
	site, err := s.loadSite()
	if err != nil {
		return err
	}
	name := s.PayProvider.Name()
	cursor, err := s.Store.PayCursor(ctx, name)
	if err != nil {
		return err
	}
	defer s.cancelLeavers(ctx)
	events, next, err := s.PayProvider.Events(ctx, cursor)
	if cursor == "" || errors.Is(err, ErrCursorGone) {
		if cursor != "" {
			s.logf("populi: payment: %s no longer keeps the last event read; reading every member's subscription", name)
		}
		return s.restart(ctx, site)
	}
	// Each customer once, in the order first named; the events after
	// the first that cannot be read are read again next time.
	type result struct {
		email, detail string
		err           error
	}
	done := map[string]result{}
	read := cursor
	for _, ev := range events {
		r, seen := done[ev.Customer]
		if !seen {
			r.email, r.detail, r.err = s.payCustomer(ctx, site, ev)
			done[ev.Customer] = r
		}
		if r.err == nil {
			r.err = s.Store.RecordPayEvent(ctx, name, ev, r.email, r.detail)
		}
		if r.err != nil {
			if err == nil {
				err = r.err
			}
			break
		}
		read = ev.ID
	}
	if err == nil {
		read = next
	}
	if read != cursor {
		if e := s.Store.SetPayCursor(ctx, name, read); e != nil {
			return e
		}
	}
	return err
}

// restart takes the newest event as the cursor, then reads every
// member's subscription: what changed while no event was being read is
// read that way, and what changes from now on from the events.
func (s *Service) restart(ctx context.Context, site Site) error {
	name := s.PayProvider.Name()
	_, newest, err := s.PayProvider.Events(ctx, "")
	if err != nil {
		return fmt.Errorf("reading %s's events: %w", name, err)
	}
	if _, err := s.syncPayments(ctx, site); err != nil {
		return err
	}
	if newest == "" {
		return nil
	}
	return s.Store.SetPayCursor(ctx, name, newest)
}

// payCustomer reads again the subscription of the customer an event
// names, and answers the member and what the provider said, for the
// event's record.  A customer who is no member here (another site
// sharing the account, or a member since removed) is only recorded.
func (s *Service) payCustomer(ctx context.Context, site Site, ev PayEvent) (string, string, error) {
	m, err := s.Store.ByCustomer(ctx, s.PayProvider.Name(), ev.Customer)
	switch {
	case errors.Is(err, ErrNoMember):
		return "", "no member here: " + ev.Customer, nil
	case err != nil:
		return "", "", err
	}
	detail, err := s.refreshMember(ctx, site, m)
	if err != nil {
		return "", "", fmt.Errorf("reading the subscription of %s (event %s): %w", m.Email, ev.ID, err)
	}
	return m.Email, detail, nil
}

// refreshMember reads a member's subscription again, and logs a change
// of the level it gives.  It answers what the provider said, for the
// record.
func (s *Service) refreshMember(ctx context.Context, site Site, m Member) (string, error) {
	grace := GraceOf(s.Payment)
	before := site.LevelOf(m, s.now(), grace)
	if err := s.refreshBilling(ctx, site, m); err != nil {
		return "", err
	}
	after, err := s.Store.Get(ctx, m.Email)
	if err != nil {
		return "", err
	}
	b := after.Billing
	detail := b.Status
	if b.Level != "" {
		detail += " " + b.Level
	}
	if !b.PaidThrough.IsZero() {
		detail += " through " + b.PaidThrough.Format(time.RFC3339)
	}
	if now := site.LevelOf(after, s.now(), grace); now != before {
		s.logf("populi: payment: %s: %s; the level is %s (was %s)", m.Email, detail, orNone(now), orNone(before))
	}
	return detail, nil
}

func orNone(level string) string {
	if level == "" {
		return "none"
	}
	return level
}

// SyncResult says what a reading of every member's subscription did.
type SyncResult struct {
	Read    int
	Changed int
	Failed  int
}

// SyncPayments reads every member's subscription from the provider
// (populi payment sync): for a populi stopped longer than the provider
// keeps its events, or to check.
func (s *Service) SyncPayments(ctx context.Context) (SyncResult, error) {
	if s.PayProvider == nil {
		return SyncResult{}, errors.New("this site takes no payments (populi.yaml has no payment)")
	}
	site, err := s.loadSite()
	if err != nil {
		return SyncResult{}, err
	}
	return s.syncPayments(ctx, site)
}

func (s *Service) syncPayments(ctx context.Context, site Site) (SyncResult, error) {
	var r SyncResult
	list, err := s.Store.List(ctx)
	if err != nil {
		return r, err
	}
	name := s.PayProvider.Name()
	var first error
	for _, m := range list {
		if m.Billing.Customer == "" || m.Billing.Provider != name {
			continue
		}
		before := m.Billing
		if _, err := s.refreshMember(ctx, site, m); err != nil {
			s.logf("populi: payment: reading the subscription of %s: %v", m.Email, err)
			r.Failed++
			if first == nil {
				first = err
			}
			continue
		}
		r.Read++
		if after, err := s.Store.Get(ctx, m.Email); err == nil && !sameBilling(after.Billing, before) {
			r.Changed++
		}
	}
	if first != nil {
		return r, fmt.Errorf("%d of %d subscriptions could not be read; the first: %w", r.Failed, r.Failed+r.Read, first)
	}
	return r, nil
}

// sameBilling reports whether two readings of a subscription agree.
func sameBilling(a, b Billing) bool {
	return a.Provider == b.Provider && a.Customer == b.Customer && a.Subscription == b.Subscription &&
		a.Status == b.Status && a.Level == b.Level &&
		a.PaidThrough.Equal(b.PaidThrough) && a.Ends.Equal(b.Ends)
}

// cancelLeavers cancels the subscription of a member who is no longer
// active and still has one: its cancel failed when they left.
func (s *Service) cancelLeavers(ctx context.Context) {
	list, err := s.Store.List(ctx)
	if err != nil {
		s.logf("populi: %v", err)
		return
	}
	for _, m := range list {
		if m.State != StateActive && m.Billing.Subscription != "" {
			s.cancelBilling(ctx, m)
		}
	}
}
