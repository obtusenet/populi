// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Mail on publish (populi-setup(7)): when membership is on, only
// members get mail about a new page, those who turned it on, whose
// address works, and only about a page they can read.  Each gets a
// message of their own, with an unsubscribe link that needs no sign-in
// and the one-click headers of RFC 8058.  The messages are queued
// (queue.go) and handed to the configured provider (provider.go).

// Mail is how populi sends mail.
type Mail struct {
	// From is the sender, an address or "Name <address>".  Required to
	// send.
	From string `yaml:"from,omitempty"`
	// Provider is the provider that delivers it (provider.go);
	// "sendmail" when not given.
	Provider string `yaml:"provider,omitempty"`
	// Sendmail is the mail system's sendmail program; /usr/sbin/sendmail
	// when not given.
	Sendmail string `yaml:"sendmail,omitempty"`
	// Bounces is the address bounces go to, as local@domain: each
	// message is sent from local+<token>@domain (VERP), so a bounce
	// says which message, and whose, it was.  Empty: the sender's
	// address, and bounces are not read.
	Bounces string `yaml:"bounces,omitempty"`
	// Mailgun is the mailgun provider's settings (mailgun.go).
	Mailgun *Mailgun `yaml:"mailgun,omitempty"`
}

// ProviderName is the provider the configuration names.
func (m Mail) ProviderName() string {
	if m.Provider == "" {
		return "sendmail"
	}
	return m.Provider
}

// Envelope is the envelope sender of the message of token: the bounce
// address with the token, or the sender's address.
func (m Mail) Envelope(token string) (string, error) {
	if m.Bounces == "" {
		a, err := mail.ParseAddress(m.From)
		if err != nil {
			return "", fmt.Errorf("mail.from %q: %w", m.From, err)
		}
		return a.Address, nil
	}
	local, domain, _ := strings.Cut(m.Bounces, "@")
	return local + "+" + token + "@" + domain, nil
}

// check validates the mail section.
func (m Mail) check() error {
	if m.From != "" {
		if _, err := mail.ParseAddress(m.From); err != nil {
			return fmt.Errorf("mail.from %q: %w", m.From, err)
		}
	}
	if m.Bounces != "" {
		a, err := mail.ParseAddress(m.Bounces)
		local, domain, ok := strings.Cut(m.Bounces, "@")
		if err != nil || a.Address != m.Bounces || !ok || local == "" || domain == "" || strings.Contains(local, "+") {
			return fmt.Errorf("mail.bounces %q: one address, local@domain, with no + in it", m.Bounces)
		}
	}
	if _, ok := providers[m.ProviderName()]; !ok {
		return fmt.Errorf("mail.provider: %q is not one of %s", m.Provider, strings.Join(ProviderNames(), ", "))
	}
	if m.ProviderName() == "mailgun" || m.Mailgun != nil {
		if err := m.Mailgun.check(); err != nil {
			return err
		}
	}
	return nil
}

// SendmailPath is the sendmail program to run.
func (m Mail) SendmailPath() string {
	if m.Sendmail == "" {
		return "/usr/sbin/sendmail"
	}
	return m.Sendmail
}

// Published is what the mail says of a page: its title, description
// and address, and the levels it reaches (none: a public page).
type Published struct {
	Slug        string
	Title       string
	Description string
	URL         string
	Reach       []string
}

// UnsubscribeURL is the link in a member's mail that turns it off.
func UnsubscribeURL(site Site, key string) string {
	return site.BaseURL + strings.TrimRight(site.Membership.Service, "/") + "/unsubscribe?key=" + url.QueryEscape(key)
}

// oneLine refuses a header value that would start another header.
func oneLine(name, v string) error {
	if strings.ContainsAny(v, "\r\n") {
		return fmt.Errorf("members: the mail's %s has a line break", name)
	}
	return nil
}

// Compose writes the message to one member about a page.  token, when
// not empty, makes its Message-ID, <token@the sender's domain>, by
// which a provider's reports and a bounce name it.
func Compose(site Site, from string, m Member, p Published, now time.Time, token string) ([]byte, error) {
	sender, err := mail.ParseAddress(from)
	if err != nil {
		return nil, fmt.Errorf("members: mail.from %q: %w", from, err)
	}
	to, err := mail.ParseAddress(m.Email)
	if err != nil {
		return nil, fmt.Errorf("members: %q: %w", m.Email, err)
	}
	if m.Name != "" {
		to.Name = m.Name
	}
	title := p.Title
	if title == "" {
		title = p.Slug
	}
	unsub := UnsubscribeURL(site, m.UnsubscribeKey)
	for name, v := range map[string]string{"title": title, "address": p.URL, "unsubscribe link": unsub} {
		if err := oneLine(name, v); err != nil {
			return nil, err
		}
	}
	var b bytes.Buffer
	h := func(k, v string) { fmt.Fprintf(&b, "%s: %s\r\n", k, v) }
	h("From", sender.String())
	h("To", to.String())
	h("Subject", mime.QEncoding.Encode("utf-8", title))
	h("Date", now.Format(time.RFC1123Z))
	if token != "" {
		_, domain, _ := strings.Cut(sender.Address, "@")
		h("Message-ID", "<"+token+"@"+domain+">")
	}
	h("MIME-Version", "1.0")
	h("Content-Type", "text/plain; charset=utf-8")
	h("Content-Transfer-Encoding", "8bit")
	// RFC 8058: a mail program may offer one-click unsubscribing, which
	// posts List-Unsubscribe=One-Click to this link.
	h("List-Unsubscribe", "<"+unsub+">")
	h("List-Unsubscribe-Post", "List-Unsubscribe=One-Click")
	h("Auto-Submitted", "auto-generated")
	b.WriteString("\r\n")
	body := &strings.Builder{}
	if m.Name != "" {
		fmt.Fprintf(body, "Hello %s,\n\n", m.Name)
	}
	fmt.Fprintf(body, "%s has published:\n\n%s\n", site.Title, title)
	if p.Description != "" {
		fmt.Fprintf(body, "\n%s\n", p.Description)
	}
	if p.URL != "" {
		fmt.Fprintf(body, "\n%s\n", p.URL)
	}
	fmt.Fprintf(body, "\n-- \nYou get this mail as a member of %s. To stop it:\n%s\n", site.Title, unsub)
	b.WriteString(strings.ReplaceAll(body.String(), "\n", "\r\n"))
	return b.Bytes(), nil
}

// Delivery is what a run of the queue did.
type Delivery struct {
	Queued   int // messages queued for the publish
	Sent     int
	Retrying int // to be sent again later
	Failed   int
	Errors   []error
}

// MailPublished queues the publish of key for the members who should
// hear of the page (of every level when it is public, else of the levels
// it reaches) and sends what the queue has due.  A publish queued
// already queues nothing.  One message that fails does not stop the
// others.
func MailPublished(ctx context.Context, store *Store, contentDir string, site Site, m Mail, prov Provider, grace time.Duration, key string, p Published, now time.Time) Delivery {
	if !site.MembershipOn() {
		return Delivery{}
	}
	if m.From == "" {
		return Delivery{Errors: []error{errors.New("members: mail.from is not set in the configuration: nobody mailed")}}
	}
	license := ""
	if site.Membership.License != "" {
		v, err := LicenseVersion(contentDir, site)
		if err != nil {
			return Delivery{Errors: []error{fmt.Errorf("members: the license page: %w", err)}}
		}
		license = v
	}
	all, err := store.Recipients(ctx, nil, license)
	if err != nil {
		return Delivery{Errors: []error{err}}
	}
	// A restricted page goes to the members whose level, as it is now
	// (LevelOf: a lapsed subscription is not), is one it reaches; a
	// public page to every member.
	var list []Member
	for _, mem := range all {
		if len(p.Reach) == 0 || slices.Contains(p.Reach, site.LevelOf(mem, now, grace)) {
			list = append(list, mem)
		}
	}
	n, err := store.Enqueue(ctx, key, p, list, now)
	if err != nil {
		return Delivery{Errors: []error{err}}
	}
	d := Deliver(ctx, store, site, m, prov, now)
	d.Queued = n
	return d
}

// deliverBatch is how many messages one run of the queue claims.
const deliverBatch = 100

// Deliver sends what the queue has due, through prov.  A member who no
// longer gets mail (unsubscribed, bounced, left) since the message was
// queued is not sent it.
func Deliver(ctx context.Context, store *Store, site Site, m Mail, prov Provider, now time.Time) Delivery {
	var d Delivery
	for {
		batch, err := store.Claim(ctx, now, deliverBatch)
		if err != nil {
			d.Errors = append(d.Errors, err)
			return d
		}
		for _, q := range batch {
			id, sendErr := deliverOne(ctx, store, site, m, prov, q, now)
			state, err := store.Finish(ctx, q, prov.Name(), id, sendErr, now)
			if err != nil {
				d.Errors = append(d.Errors, err)
				continue
			}
			switch state {
			case "sent":
				d.Sent++
			case "queued":
				d.Retrying++
				d.Errors = append(d.Errors, fmt.Errorf("members: %s, to be sent again: %w", q.Email, sendErr))
			default:
				d.Failed++
				d.Errors = append(d.Errors, fmt.Errorf("members: %s: %w", q.Email, sendErr))
			}
		}
		if len(batch) < deliverBatch {
			return d
		}
	}
}

// errNoLongerMailed is a queued message whose member no longer gets
// mail.
var errNoLongerMailed = errors.New("the member no longer gets mail")

func deliverOne(ctx context.Context, store *Store, site Site, m Mail, prov Provider, q Queued, now time.Time) (string, error) {
	mem, err := store.Get(ctx, q.Email)
	if errors.Is(err, ErrNoMember) {
		return "", errNoLongerMailed
	}
	if err != nil {
		return "", TemporaryError{err}
	}
	if mem.State != StateActive || !mem.MailPosts || mem.MailState != MailOK {
		return "", errNoLongerMailed
	}
	msg, err := Compose(site, m.From, mem, q.Page, now, q.Token)
	if err != nil {
		return "", err
	}
	env, err := m.Envelope(q.Token)
	if err != nil {
		return "", err
	}
	return prov.Send(ctx, Outgoing{To: mem.Email, Envelope: env, Token: q.Token, Message: msg})
}

// orgDomain is a domain's organizational domain, as DMARC's relaxed
// alignment compares them: here its last two labels, which is right for
// most domains (not for, say, example.co.uk).
func orgDomain(d string) string {
	d = strings.ToLower(strings.TrimSuffix(d, "."))
	labels := strings.Split(d, ".")
	if len(labels) <= 2 {
		return d
	}
	return strings.Join(labels[len(labels)-2:], ".")
}

// domainOf is an address's domain.
func domainOf(addr string) string {
	a, err := mail.ParseAddress(addr)
	if err != nil {
		return ""
	}
	_, d, _ := strings.Cut(a.Address, "@")
	return strings.ToLower(d)
}

// Warnings are what in the mail section is likely to send the mail to
// spam, though it is not wrong as such: receivers that apply the From
// domain's DMARC policy pass a message only when SPF (the envelope
// sender's domain) or DKIM (the signing domain) aligns with the From
// domain, and here neither can.
func (m Mail) Warnings() []string {
	from := domainOf(m.From)
	if from == "" {
		return nil
	}
	var auth, what string
	switch {
	case m.ProviderName() == "mailgun" && m.Mailgun != nil:
		auth = strings.ToLower(m.Mailgun.Domain)
		what = "mail.mailgun.domain " + auth + " (which Mailgun's SPF and DKIM pass for)"
	case m.Bounces != "":
		auth = domainOf(m.Bounces)
		what = "mail.bounces' domain " + auth + " (the envelope sender's, which SPF passes for)"
	default:
		return nil
	}
	if auth == "" || orgDomain(auth) == orgDomain(from) {
		return nil
	}
	return []string{fmt.Sprintf("mail.from's domain %s and %s share no organizational domain: "+
		"where %s has a DMARC policy (quarantine, reject), the mail fails it and goes to spam or is refused; "+
		"send from an address at %s, or at a domain under the same organizational domain "+
		"(examples/mail/mail-check -f %s %s says what DMARC makes of it)", from, what, from, auth, from, auth)}
}
