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

// The mail queue (populi(8), MAIL).  A published page is queued
// once, a message for each member to mail; the queue is sent by
// mail-publish at once and by the service after, which retries what
// failed for a while.  A publish is known by a key (the page and its
// published text), so a hook run twice queues nothing the second time.

// Retries: a message that failed for a reason that may pass is sent
// again after these waits, until it is older than GiveUpAfter.
var retryAfter = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}

// GiveUpAfter is how long a message is tried for.
const GiveUpAfter = 24 * time.Hour

// claimFor is how long a message being sent is another sender's: one
// whose sender stopped half way is taken back after it.
const claimFor = 10 * time.Minute

// The bounce policy: a hard bounce, or SoftBounces soft ones within
// SoftBounceWindow, marks the address bounced; a complaint marks it
// complained.
const (
	SoftBounces      = 3
	SoftBounceWindow = 30 * 24 * time.Hour
)

// Queued is a message of the queue, with what composing it needs.
type Queued struct {
	ID       int64
	Email    string
	Token    string
	Attempts int
	Created  time.Time
	Page     Published
}

// Enqueue queues a publish (key: the page and its published text) for
// the members to mail.  It answers how many messages it queued: none
// when the publish was queued already.
func (s *Store) Enqueue(ctx context.Context, key string, p Published, to []Member, now time.Time) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("members: %w", err)
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO mail_publishes (key, slug, title, description, url, created_at)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (key) DO NOTHING`,
		key, p.Slug, p.Title, p.Description, p.URL, stamp(now))
	if err != nil {
		return 0, fmt.Errorf("members: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, nil
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("members: %w", err)
	}
	for _, m := range to {
		token, err := newToken()
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO mail_queue (publish_id, email, token, next_at)
			VALUES (?, ?, ?, ?)`, id, m.Email, token, stamp(now)); err != nil {
			return 0, fmt.Errorf("members: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("members: %w", err)
	}
	return len(to), nil
}

// newToken is a message's token: 12 random bytes in hex, short enough
// for the local part of an address.
func newToken() (string, error) {
	k, err := newKey()
	if err != nil {
		return "", err
	}
	return k[:24], nil
}

// Claim takes up to limit messages that are due, for this sender alone:
// queued ones whose time has come, and ones another sender claimed and
// did not finish.
func (s *Store) Claim(ctx context.Context, now time.Time, limit int) ([]Queued, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("members: %w", err)
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT q.id, q.email, q.token, q.attempts, p.created_at,
			p.slug, p.title, p.description, p.url
		FROM mail_queue q JOIN mail_publishes p ON p.id = q.publish_id
		WHERE (q.state = 'queued' AND q.next_at <= ?) OR (q.state = 'sending' AND q.claimed_at < ?)
		ORDER BY q.id LIMIT ?`, stamp(now), stamp(now.Add(-claimFor)), limit)
	if err != nil {
		return nil, fmt.Errorf("members: %w", err)
	}
	var out []Queued
	for rows.Next() {
		var q Queued
		var created string
		if err := rows.Scan(&q.ID, &q.Email, &q.Token, &q.Attempts, &created,
			&q.Page.Slug, &q.Page.Title, &q.Page.Description, &q.Page.URL); err != nil {
			rows.Close()
			return nil, fmt.Errorf("members: %w", err)
		}
		q.Created = parseTime(created)
		out = append(out, q)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("members: %w", err)
	}
	for _, q := range out {
		if _, err := tx.ExecContext(ctx, `UPDATE mail_queue SET state = 'sending', claimed_at = ? WHERE id = ?`,
			stamp(now), q.ID); err != nil {
			return nil, fmt.Errorf("members: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("members: %w", err)
	}
	return out, nil
}

// Finish records what became of a claimed message: sent (sendErr nil),
// to be sent again (a TemporaryError while there is time), or failed.
// It answers the message's new state.
func (s *Store) Finish(ctx context.Context, q Queued, provider, providerID string, sendErr error, now time.Time) (string, error) {
	attempts := q.Attempts + 1
	state, next, msg := "sent", now, ""
	switch {
	case sendErr == nil:
	case IsTemporary(sendErr) && attempts <= len(retryAfter) && now.Sub(q.Created) < GiveUpAfter:
		state, next, msg = "queued", now.Add(retryAfter[attempts-1]), sendErr.Error()
	default:
		state, msg = "failed", sendErr.Error()
	}
	sent := sql.NullString{}
	if state == "sent" {
		sent = sql.NullString{String: stamp(now), Valid: true}
	}
	_, err := s.db.ExecContext(ctx, `UPDATE mail_queue SET state = ?, attempts = ?, next_at = ?, claimed_at = NULL,
		provider = ?, provider_id = ?, error = ?, sent_at = ? WHERE id = ?`,
		state, attempts, stamp(next), provider, providerID, msg, sent, q.ID)
	if err != nil {
		return state, fmt.Errorf("members: %w", err)
	}
	return state, nil
}

// QueuedMessage is a row of the queue, as the administration shows it.
type QueuedMessage struct {
	ID         int64
	Slug       string
	Title      string
	Email      string
	State      string
	Attempts   int
	Provider   string
	ProviderID string
	Error      string
	Queued     time.Time
	Sent       time.Time
}

// Messages answers the latest limit messages of the queue, newest
// first.
func (s *Store) Messages(ctx context.Context, limit int) ([]QueuedMessage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT q.id, p.slug, p.title, q.email, q.state, q.attempts,
			q.provider, q.provider_id, q.error, p.created_at, COALESCE(q.sent_at, '')
		FROM mail_queue q JOIN mail_publishes p ON p.id = q.publish_id
		ORDER BY q.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("members: %w", err)
	}
	defer rows.Close()
	var out []QueuedMessage
	for rows.Next() {
		var m QueuedMessage
		var queued, sent string
		if err := rows.Scan(&m.ID, &m.Slug, &m.Title, &m.Email, &m.State, &m.Attempts,
			&m.Provider, &m.ProviderID, &m.Error, &queued, &sent); err != nil {
			return nil, fmt.Errorf("members: %w", err)
		}
		m.Queued, m.Sent = parseTime(queued), parseTime(sent)
		out = append(out, m)
	}
	return out, rows.Err()
}

// ByToken answers the queued message of a token: its id and address.
func (s *Store) ByToken(ctx context.Context, token string) (int64, string, error) {
	var id int64
	var email string
	err := s.db.QueryRowContext(ctx, `SELECT id, email FROM mail_queue WHERE token = ?`, token).Scan(&id, &email)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", ErrNoMember
	}
	if err != nil {
		return 0, "", fmt.Errorf("members: %w", err)
	}
	return id, email, nil
}

// Bounce records a bounce or a complaint (an event id seen before is
// kept once), and applies the policy to the member's address.  It
// answers the address's state after.
func (s *Store) Bounce(ctx context.Context, email, kind, source, detail, eventID string, queueID int64, now time.Time) (string, error) {
	email = NormalizeEmail(email)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("members: %w", err)
	}
	defer tx.Rollback()
	ev := sql.NullString{String: eventID, Valid: eventID != ""}
	qid := sql.NullInt64{Int64: queueID, Valid: queueID != 0}
	res, err := tx.ExecContext(ctx, `INSERT INTO mail_bounces (email, at, kind, source, detail, event_id, queue_id)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (event_id) DO NOTHING`,
		email, stamp(now), kind, source, detail, ev, qid)
	if err != nil {
		return "", fmt.Errorf("members: %w", err)
	}
	state := ""
	if n, _ := res.RowsAffected(); n > 0 {
		switch kind {
		case BounceHard:
			state = MailBounced
		case BounceComplaint:
			state = MailComplained
		case BounceSoft:
			var n int
			// Within the window, and after the address was last said
			// to work (mail_state_at of an address that is ok).
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM mail_bounces
				WHERE email = ? AND kind = 'soft' AND at >= ?
				AND at > COALESCE((SELECT mail_state_at FROM members WHERE email = ? AND mail_state = 'ok'), '')`,
				email, stamp(now.Add(-SoftBounceWindow)), email).Scan(&n); err != nil {
				return "", fmt.Errorf("members: %w", err)
			}
			if n >= SoftBounces {
				state = MailBounced
			}
		}
	}
	if state != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE members SET mail_state = ?, mail_state_at = ?
			WHERE email = ? AND mail_state = 'ok'`, state, stamp(now), email); err != nil {
			return "", fmt.Errorf("members: %w", err)
		}
	}
	var after string
	err = tx.QueryRowContext(ctx, `SELECT mail_state FROM members WHERE email = ?`, email).Scan(&after)
	if errors.Is(err, sql.ErrNoRows) {
		after = ""
	} else if err != nil {
		return "", fmt.Errorf("members: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("members: %w", err)
	}
	return after, nil
}

// Cursor answers where a provider's events were read up to ("" for
// never), and SetCursor records it.
func (s *Store) Cursor(ctx context.Context, provider string) (string, error) {
	var c string
	err := s.db.QueryRowContext(ctx, `SELECT cursor FROM mail_cursor WHERE provider = ?`, provider).Scan(&c)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("members: %w", err)
	}
	return c, nil
}

func (s *Store) SetCursor(ctx context.Context, provider, cursor string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO mail_cursor (provider, cursor) VALUES (?, ?)
		ON CONFLICT (provider) DO UPDATE SET cursor = excluded.cursor`, provider, cursor)
	if err != nil {
		return fmt.Errorf("members: %w", err)
	}
	return nil
}

// RunMail sends what the mail queue has due every period, until ctx is
// done: messages to send again, and any a mail-publish left.  What it
// did is logged when it did anything.
func (s *Service) RunMail(ctx context.Context, period time.Duration) {
	if s.Provider == nil {
		return
	}
	t := time.NewTicker(period)
	defer t.Stop()
	var polled time.Time
	for {
		s.mailOnce(ctx)
		if p, ok := s.Provider.(Poller); ok && s.now().Sub(polled) >= p.PollEvery() {
			polled = s.now()
			s.pollEvents(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// mailOnce is one run of the queue.
func (s *Service) mailOnce(ctx context.Context) {
	site, err := s.loadSite()
	if err != nil || !site.MembershipOn() {
		return
	}
	d := Deliver(ctx, s.Store, site, s.Mail, s.Provider, s.now())
	if d.Sent+d.Retrying+d.Failed > 0 {
		s.logf("populi: mail (%s): sent %d, to send again %d, failed %d", s.Provider.Name(), d.Sent, d.Retrying, d.Failed)
	}
	for _, e := range d.Errors {
		s.logf("populi: %v", e)
	}
}

// Poller is an EventSource that says how often to read it.
type Poller interface {
	EventSource
	PollEvery() time.Duration
}

// pollEvents reads what the provider says became of the mail since the
// last read, and records each failure or complaint against its member
// (and its message, when the provider gives its token back).
func (s *Service) pollEvents(ctx context.Context) {
	es, ok := s.Provider.(EventSource)
	if !ok {
		return
	}
	name := s.Provider.Name()
	cursor, err := s.Store.Cursor(ctx, name)
	if err != nil {
		s.logf("populi: %v", err)
		return
	}
	events, next, err := es.Events(ctx, cursor)
	if err != nil {
		s.logf("populi: reading %s's events: %v", name, err)
	}
	recorded := 0
	for _, ev := range events {
		email, qid := ev.Email, int64(0)
		if ev.Token != "" {
			if id, e, err := s.Store.ByToken(ctx, ev.Token); err == nil {
				qid = id
				if email == "" {
					email = e
				}
			}
		}
		state, err := s.Store.Bounce(ctx, email, ev.Kind, name, ev.Detail, ev.ID, qid, ev.At)
		if err != nil {
			s.logf("populi: %v", err)
			continue
		}
		recorded++
		if state != MailOK && state != "" {
			s.logf("populi: %s: %s (%s): the address is %s", name, email, ev.Detail, state)
		}
	}
	if err == nil && next != cursor {
		if err := s.Store.SetCursor(ctx, name, next); err != nil {
			s.logf("populi: %v", err)
		}
	}
}

// BounceRecord is a row of the bounces, as the administration shows it.
type BounceRecord struct {
	At     time.Time
	Email  string
	Kind   string
	Source string
	Detail string
}

// Bounces answers the latest limit bounces and complaints, newest
// first.
func (s *Store) Bounces(ctx context.Context, limit int) ([]BounceRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT at, email, kind, source, detail FROM mail_bounces
		ORDER BY at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("members: %w", err)
	}
	defer rows.Close()
	var out []BounceRecord
	for rows.Next() {
		var b BounceRecord
		var at string
		if err := rows.Scan(&at, &b.Email, &b.Kind, &b.Source, &b.Detail); err != nil {
			return nil, fmt.Errorf("members: %w", err)
		}
		b.At = parseTime(at)
		out = append(out, b)
	}
	return out, rows.Err()
}

// ClearMailState says a member's address works again (the
// administrator's word): mail is sent to it again, when the member has
// it on.  The bounces stay, as the record; mail_state_at keeps when it
// was cleared, and soft bounces before then no longer count.
func (s *Store) ClearMailState(ctx context.Context, email string, now time.Time) error {
	return s.update(ctx, `UPDATE members SET mail_state = 'ok', mail_state_at = ? WHERE email = ?`,
		stamp(now), NormalizeEmail(email))
}
