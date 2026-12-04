// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The database: one SQLite file, shared with add-ons, which keep their
// own tables named <addon>_… and read the members table; only
// populi writes it (populi-setup(7)).

// The states of a member.
const (
	// StateActive is a member: what they may read follows their level.
	StateActive = "active"
	// StateDeleting is a member who asked for their account to be
	// deleted: they read nothing, and get no mail.  Their signet
	// account is locked by the administrator.
	StateDeleting = "deleting"
	// StateDeleted is a member whose signet account the administrator
	// has locked or deleted, after they asked: the record stays, so the
	// address cannot sign up again unnoticed.
	StateDeleted = "deleted"
)

// The answers to the license.
const (
	LicenseAccepted = "accepted"
	LicenseDeclined = "declined"
)

// Member is a row of the members table.
type Member struct {
	ID    int64
	Email string // lowercase, as signet's account
	Name  string
	Level string
	State string
	// LicenseVersion is the version of the license the member last
	// answered, LicenseAnswer the answer; both empty for none.
	LicenseVersion string
	LicenseAnswer  string
	MailPosts      bool
	// UnsubscribeKey is the key of the unsubscribe link in mail: made
	// when mail is first turned on, kept after.
	UnsubscribeKey string
	CreatedAt      time.Time
	LastSeenAt     time.Time // zero for never
	LicenseAt      time.Time // zero for never
	DeleteAt       time.Time // when they asked to be deleted; zero for never
	// Billing is what the payment provider last said of the member's
	// subscription; empty for a member who never paid.
	Billing Billing
	// Grant is a paid level an administrator gave without payment;
	// empty for none.
	Grant Grant
	// MailState is what the mail system says of the address: MailOK,
	// MailBounced or MailComplained.  Mail goes only to MailOK.
	// MailStateAt is when it bounced or complained, or, for MailOK,
	// when it was last said to work again (zero for never).
	MailState   string
	MailStateAt time.Time
}

// Billing is what a payment provider said of a member's subscription:
// facts, as read, from which the member's level is computed
// (populi-setup(7), PAYMENT).
type Billing struct {
	// Provider is the payment provider's name ("stripe"); empty for a
	// member who has none.
	Provider string
	// Customer and Subscription are the provider's ids of the member
	// and of their subscription; Subscription is empty when they have
	// none, or it has ended.
	Customer     string
	Subscription string
	// Status is the subscription's status as the provider says it
	// (Stripe: active, past_due, canceled...).
	Status string
	// Level is the level of the subscription's current price (the
	// price's lookup key); empty for a price that names no level.
	Level string
	// PaidThrough is the end of the period paid for; zero for none.
	PaidThrough time.Time
	// Ends is when a subscription the member cancelled ends; zero when
	// it renews.
	Ends time.Time
}

// Grant is a paid level given by an administrator, without payment.
type Grant struct {
	// Level is the level given; empty for no grant.
	Level string
	// By is who gave it: the administrator's address.
	By string
	At time.Time
}

// The states of a member's address.
const (
	MailOK = "ok"
	// MailBounced: a hard bounce, or soft ones (SoftBounces within
	// SoftBounceWindow).
	MailBounced = "bounced"
	// MailComplained: the member reported the mail as spam, which is
	// taken as an unsubscribe.
	MailComplained = "complained"
)

const schema = `
CREATE TABLE IF NOT EXISTS members (
	id                    INTEGER PRIMARY KEY,
	email                 TEXT NOT NULL UNIQUE,
	name                  TEXT NOT NULL DEFAULT '',
	level                 TEXT NOT NULL,
	state                 TEXT NOT NULL DEFAULT 'active'
	                      CHECK (state IN ('active', 'deleting', 'deleted')),
	created_at            TEXT NOT NULL,
	last_seen_at          TEXT,
	license_version       TEXT NOT NULL DEFAULT '',
	license_answer        TEXT NOT NULL DEFAULT ''
	                      CHECK (license_answer IN ('', 'accepted', 'declined')),
	license_answered_at   TEXT,
	mail_posts            INTEGER NOT NULL DEFAULT 0,
	unsubscribe_key       TEXT UNIQUE,
	paid_through          TEXT,
	provider              TEXT,
	provider_customer     TEXT,
	provider_subscription TEXT,
	delete_requested_at   TEXT
);
CREATE TABLE IF NOT EXISTS members_schema (version INTEGER NOT NULL);
`

// migrations bring a database of schema version i+1 to i+2: migrations[0]
// is from 1 to 2.  Each runs in one transaction with the version's
// change.
var migrations = []string{
	// 2 (0.29.0): mail providers.  A member's address has a state; a
	// published page is mailed through a queue; bounces and complaints
	// are kept; a provider's events are read from a cursor.
	`ALTER TABLE members ADD COLUMN mail_state TEXT NOT NULL DEFAULT 'ok'
		CHECK (mail_state IN ('ok', 'bounced', 'complained'));
	ALTER TABLE members ADD COLUMN mail_state_at TEXT;
	CREATE TABLE mail_publishes (
		id          INTEGER PRIMARY KEY,
		key         TEXT NOT NULL UNIQUE,
		slug        TEXT NOT NULL,
		title       TEXT NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '',
		url         TEXT NOT NULL DEFAULT '',
		created_at  TEXT NOT NULL
	);
	CREATE TABLE mail_queue (
		id          INTEGER PRIMARY KEY,
		publish_id  INTEGER NOT NULL REFERENCES mail_publishes (id),
		email       TEXT NOT NULL,
		token       TEXT NOT NULL UNIQUE,
		state       TEXT NOT NULL DEFAULT 'queued'
		            CHECK (state IN ('queued', 'sending', 'sent', 'failed')),
		attempts    INTEGER NOT NULL DEFAULT 0,
		next_at     TEXT NOT NULL,
		claimed_at  TEXT,
		provider    TEXT NOT NULL DEFAULT '',
		provider_id TEXT NOT NULL DEFAULT '',
		error       TEXT NOT NULL DEFAULT '',
		sent_at     TEXT,
		UNIQUE (publish_id, email)
	);
	CREATE INDEX mail_queue_due ON mail_queue (state, next_at);
	CREATE TABLE mail_bounces (
		id       INTEGER PRIMARY KEY,
		email    TEXT NOT NULL,
		at       TEXT NOT NULL,
		kind     TEXT NOT NULL CHECK (kind IN ('hard', 'soft', 'complaint')),
		source   TEXT NOT NULL,
		detail   TEXT NOT NULL DEFAULT '',
		event_id TEXT UNIQUE,
		queue_id INTEGER
	);
	CREATE INDEX mail_bounces_email ON mail_bounces (email, at);
	CREATE TABLE mail_cursor (
		provider TEXT PRIMARY KEY,
		cursor   TEXT NOT NULL
	);`,
	// 3 (0.2.0): payment.  The provider's facts of a member's
	// subscription (provider, provider_customer and
	// provider_subscription were in the first schema, unused until
	// now), a level an administrator gave without payment, the
	// provider's events read (kept once each) and their cursor.
	`ALTER TABLE members ADD COLUMN pay_status TEXT NOT NULL DEFAULT '';
	ALTER TABLE members ADD COLUMN pay_level   TEXT NOT NULL DEFAULT '';
	ALTER TABLE members ADD COLUMN pay_ends    TEXT;
	ALTER TABLE members ADD COLUMN grant_level TEXT NOT NULL DEFAULT '';
	ALTER TABLE members ADD COLUMN grant_by    TEXT NOT NULL DEFAULT '';
	ALTER TABLE members ADD COLUMN grant_at    TEXT;
	CREATE UNIQUE INDEX members_customer ON members (provider, provider_customer)
		WHERE provider_customer IS NOT NULL AND provider_customer != '';
	CREATE TABLE pay_events (
		id       INTEGER PRIMARY KEY,
		provider TEXT NOT NULL,
		event_id TEXT NOT NULL,
		type     TEXT NOT NULL,
		at       TEXT NOT NULL,
		email    TEXT NOT NULL DEFAULT '',
		detail   TEXT NOT NULL DEFAULT '',
		UNIQUE (provider, event_id)
	);
	CREATE TABLE pay_cursor (
		provider TEXT PRIMARY KEY,
		cursor   TEXT NOT NULL
	);`,
}

// schemaVersion is the version this program writes; a database of a
// later one is refused rather than misread.
const schemaVersion = 3

// Store is the member database.
type Store struct {
	db *sql.DB
}

// ErrNoMember says there is no member of that address or key.
var ErrNoMember = errors.New("members: no such member")

// ErrExists says the address is a member already.
var ErrExists = errors.New("members: already a member")

// DirMode is the mode of the database's directory, made when it is not
// there.  SQLite makes the database and its -wal and -shm files with
// the process's umask, so the directory is what keeps the members'
// addresses from other users: scribe's user and group only.
const DirMode fs.FileMode = 0o770

// checkDir makes the database's directory when it is not there, and
// refuses one that others may enter or list.
func checkDir(path string) error {
	dir := filepath.Dir(path)
	fi, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.Mkdir(dir, DirMode); err != nil {
			return fmt.Errorf("members: %w", err)
		}
		// Mkdir's mode passes through the umask.
		if err := os.Chmod(dir, DirMode); err != nil {
			return fmt.Errorf("members: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("members: %w", err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("members: %s is not a directory", dir)
	}
	if fi.Mode().Perm()&0o007 != 0 {
		return fmt.Errorf("members: the database's directory %s is open to other users (mode %04o): keep the database in a directory of its own, mode 770 (chmod 770 %s)", dir, fi.Mode().Perm(), dir)
	}
	return nil
}

// Open opens (creating it when it is not there) the database at path.
// Its directory is made, mode 770, when it is not there, and one that
// other users may enter is refused.
func Open(path string) (*Store, error) {
	if err := checkDir(path); err != nil {
		return nil, err
	}
	// WAL lets add-ons read while the service writes; the busy timeout
	// waits out another writer instead of failing.
	dsn := "file:" + path + "?_journal_mode=WAL&_busy_timeout=5000&_foreign_keys=on&_txlock=immediate"
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("members: %w", err)
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("members: %s: %w", path, err)
	}
	var v int
	err = db.QueryRow(`SELECT version FROM members_schema`).Scan(&v)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// A new database: the first version's tables are there; the
		// migrations bring it the rest.
		if _, err := db.Exec(`INSERT INTO members_schema (version) VALUES (1)`); err != nil {
			db.Close()
			return nil, fmt.Errorf("members: %w", err)
		}
		v = 1
	case err != nil:
		db.Close()
		return nil, fmt.Errorf("members: %w", err)
	case v > schemaVersion:
		db.Close()
		return nil, fmt.Errorf("members: %s is of a later populi (schema %d, this one knows %d)", path, v, schemaVersion)
	}
	if err := migrate(db, v); err != nil {
		db.Close()
		return nil, fmt.Errorf("members: %s: %w", path, err)
	}
	return &Store{db: db}, nil
}

// migrate brings the database from version v to schemaVersion, one
// version a transaction.
func migrate(db *sql.DB, v int) error {
	for ; v < schemaVersion; v++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[v-1]); err != nil {
			tx.Rollback()
			return fmt.Errorf("schema %d to %d: %w", v, v+1, err)
		}
		if _, err := tx.Exec(`UPDATE members_schema SET version = ?`, v+1); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// NormalizeEmail is an address as the table keeps it.
func NormalizeEmail(e string) string { return strings.ToLower(strings.TrimSpace(e)) }

const cols = `id, email, name, level, state, license_version, license_answer, mail_posts,
	COALESCE(unsubscribe_key, ''), created_at, COALESCE(last_seen_at, ''),
	COALESCE(license_answered_at, ''), COALESCE(delete_requested_at, ''),
	mail_state, COALESCE(mail_state_at, ''),
	COALESCE(provider, ''), COALESCE(provider_customer, ''), COALESCE(provider_subscription, ''),
	pay_status, pay_level, COALESCE(paid_through, ''), COALESCE(pay_ends, ''),
	grant_level, grant_by, COALESCE(grant_at, '')`

func scan(row interface{ Scan(...any) error }) (Member, error) {
	var m Member
	var created, seen, licensed, deleted, paid, ends, mailAt, granted string
	b, g := &m.Billing, &m.Grant
	err := row.Scan(&m.ID, &m.Email, &m.Name, &m.Level, &m.State, &m.LicenseVersion, &m.LicenseAnswer,
		&m.MailPosts, &m.UnsubscribeKey, &created, &seen, &licensed, &deleted,
		&m.MailState, &mailAt,
		&b.Provider, &b.Customer, &b.Subscription, &b.Status, &b.Level, &paid, &ends,
		&g.Level, &g.By, &granted)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNoMember
	}
	if err != nil {
		return m, err
	}
	m.CreatedAt = parseTime(created)
	m.LastSeenAt = parseTime(seen)
	m.LicenseAt = parseTime(licensed)
	m.DeleteAt = parseTime(deleted)
	m.Billing.PaidThrough = parseTime(paid)
	m.Billing.Ends = parseTime(ends)
	m.MailStateAt = parseTime(mailAt)
	m.Grant.At = parseTime(granted)
	return m, nil
}

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// Get answers the member of an address.
func (s *Store) Get(ctx context.Context, email string) (Member, error) {
	return scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM members WHERE email = ?`, NormalizeEmail(email)))
}

// ByKey answers the member whose unsubscribe key it is.
func (s *Store) ByKey(ctx context.Context, key string) (Member, error) {
	if key == "" {
		return Member{}, ErrNoMember
	}
	return scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM members WHERE unsubscribe_key = ?`, key))
}

// Create adds a member, active, with what m gives of name, level, the
// license and mail.  An address that is a member already, in any state,
// is ErrExists.
func (s *Store) Create(ctx context.Context, m Member, now time.Time) (Member, error) {
	m.Email = NormalizeEmail(m.Email)
	var key any
	if m.MailPosts {
		k, err := newKey()
		if err != nil {
			return m, err
		}
		key = k
	}
	var licensed any
	if m.LicenseAnswer != "" {
		licensed = stamp(now)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO members
		(email, name, level, state, created_at, last_seen_at, license_version, license_answer,
		 license_answered_at, mail_posts, unsubscribe_key)
		VALUES (?, ?, ?, 'active', ?, ?, ?, ?, ?, ?, ?)`,
		m.Email, m.Name, m.Level, stamp(now), stamp(now), m.LicenseVersion, m.LicenseAnswer,
		licensed, m.MailPosts, key)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed: members.email") {
			return m, ErrExists
		}
		return m, fmt.Errorf("members: %w", err)
	}
	return s.Get(ctx, m.Email)
}

// SetLicense records a member's answer to a version of the license.
func (s *Store) SetLicense(ctx context.Context, email, version string, accepted bool, now time.Time) error {
	answer := LicenseDeclined
	if accepted {
		answer = LicenseAccepted
	}
	return s.update(ctx, `UPDATE members SET license_version = ?, license_answer = ?, license_answered_at = ?
		WHERE email = ? AND state = 'active'`, version, answer, stamp(now), NormalizeEmail(email))
}

// SetMail turns a member's mail on publish on or off.  Turned on, they
// get an unsubscribe key if they have none, and their address's state
// is cleared: a member who turns mail on again says the address works
// (the provider's own lists are cleared by the caller).
func (s *Store) SetMail(ctx context.Context, email string, on bool) error {
	email = NormalizeEmail(email)
	if !on {
		return s.update(ctx, `UPDATE members SET mail_posts = 0 WHERE email = ? AND state = 'active'`, email)
	}
	key, err := newKey()
	if err != nil {
		return err
	}
	// The member's word that the address works: an address that had
	// bounced is ok from now (mail_state_at, which the soft bounces are
	// counted after).
	return s.update(ctx, `UPDATE members SET mail_posts = 1, unsubscribe_key = COALESCE(unsubscribe_key, ?),
		mail_state_at = CASE WHEN mail_state = 'ok' THEN mail_state_at ELSE strftime('%Y-%m-%dT%H:%M:%SZ', 'now') END,
		mail_state = 'ok'
		WHERE email = ? AND state = 'active'`, key, email)
}

// Unsubscribe turns off the mail of the member whose key it is, without
// their signing in, and answers that member.
func (s *Store) Unsubscribe(ctx context.Context, key string) (Member, error) {
	m, err := s.ByKey(ctx, key)
	if err != nil {
		return m, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE members SET mail_posts = 0 WHERE id = ?`, m.ID); err != nil {
		return m, fmt.Errorf("members: %w", err)
	}
	m.MailPosts = false
	return m, nil
}

// RequestDelete flags a member who asked for their account to be
// deleted: from now they read nothing, and their mail is off.
func (s *Store) RequestDelete(ctx context.Context, email string, now time.Time) error {
	return s.update(ctx, `UPDATE members SET state = 'deleting', mail_posts = 0, delete_requested_at = ?
		WHERE email = ? AND state = 'active'`, stamp(now), NormalizeEmail(email))
}

// Seen notes that a member was seen, at most once a minute.
func (s *Store) Seen(ctx context.Context, email string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE members SET last_seen_at = ?
		WHERE email = ? AND (last_seen_at IS NULL OR last_seen_at < ?)`,
		stamp(now), NormalizeEmail(email), stamp(now.Add(-time.Minute)))
	return err
}

// update runs a change to one member; none changed is ErrNoMember.
func (s *Store) update(ctx context.Context, q string, args ...any) error {
	res, err := s.db.ExecContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("members: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNoMember
	}
	return nil
}

// newKey is an unsubscribe key: 32 random bytes in hex.
func newKey() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("members: no randomness for a key: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// Recipients answers the members to mail about a page: active, with
// mail on, who have accepted license version (when it is not empty),
// and whose level is one of levels (any level when levels is nil: a
// public page).  Ordered by address.
func (s *Store) Recipients(ctx context.Context, levels []string, license string) ([]Member, error) {
	q := `SELECT ` + cols + ` FROM members WHERE state = 'active' AND mail_posts = 1 AND unsubscribe_key IS NOT NULL
		AND mail_state = 'ok'`
	var args []any
	if license != "" {
		q += ` AND license_answer = 'accepted' AND license_version = ?`
		args = append(args, license)
	}
	if levels != nil {
		if len(levels) == 0 {
			return nil, nil
		}
		q += ` AND level IN (?` + strings.Repeat(", ?", len(levels)-1) + `)`
		for _, l := range levels {
			args = append(args, l)
		}
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY email`, args...)
	if err != nil {
		return nil, fmt.Errorf("members: %w", err)
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		m, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("members: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// List answers every member, by address.
func (s *Store) List(ctx context.Context) ([]Member, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM members ORDER BY email`)
	if err != nil {
		return nil, fmt.Errorf("members: %w", err)
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		m, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("members: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SetLevel changes a member's level.
func (s *Store) SetLevel(ctx context.Context, email, level string) error {
	return s.update(ctx, `UPDATE members SET level = ? WHERE email = ?`, level, NormalizeEmail(email))
}

// ByCustomer answers the member who is the payment provider's
// customer.
func (s *Store) ByCustomer(ctx context.Context, provider, customer string) (Member, error) {
	if provider == "" || customer == "" {
		return Member{}, ErrNoMember
	}
	return scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM members WHERE provider = ? AND provider_customer = ?`,
		provider, customer))
}

// SetBilling records what the payment provider said of a member's
// subscription, replacing what it said before.
func (s *Store) SetBilling(ctx context.Context, email string, b Billing) error {
	var paid, ends any
	if !b.PaidThrough.IsZero() {
		paid = stamp(b.PaidThrough)
	}
	if !b.Ends.IsZero() {
		ends = stamp(b.Ends)
	}
	err := s.update(ctx, `UPDATE members SET provider = ?, provider_customer = ?, provider_subscription = ?,
		pay_status = ?, pay_level = ?, paid_through = ?, pay_ends = ? WHERE email = ?`,
		b.Provider, b.Customer, b.Subscription, b.Status, b.Level, paid, ends, NormalizeEmail(email))
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return fmt.Errorf("members: %s customer %s is another member's", b.Provider, b.Customer)
	}
	return err
}

// SetGrant records a paid level an administrator gave a member without
// payment; an empty level ends the grant.
func (s *Store) SetGrant(ctx context.Context, email, level, by string, now time.Time) error {
	if level == "" {
		return s.update(ctx, `UPDATE members SET grant_level = '', grant_by = '', grant_at = NULL WHERE email = ?`,
			NormalizeEmail(email))
	}
	return s.update(ctx, `UPDATE members SET grant_level = ?, grant_by = ?, grant_at = ? WHERE email = ?`,
		level, NormalizeEmail(by), stamp(now), NormalizeEmail(email))
}

// Restore makes a member who asked to be deleted, or was, active again.
// Their mail stays off: they turn it on themselves.
func (s *Store) Restore(ctx context.Context, email string) error {
	return s.update(ctx, `UPDATE members SET state = 'active', delete_requested_at = NULL
		WHERE email = ? AND state IN ('deleting', 'deleted')`, NormalizeEmail(email))
}

// MarkDeleted records that the signet account of a member who asked to
// be deleted has been locked or deleted.
func (s *Store) MarkDeleted(ctx context.Context, email string) error {
	return s.update(ctx, `UPDATE members SET state = 'deleted' WHERE email = ? AND state = 'deleting'`, NormalizeEmail(email))
}

// Remove deletes a member's record.  An add-on's rows that refer to it
// are the add-on's to clear.
func (s *Store) Remove(ctx context.Context, email string) error {
	return s.update(ctx, `DELETE FROM members WHERE email = ?`, NormalizeEmail(email))
}
