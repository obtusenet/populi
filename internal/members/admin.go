// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"strings"

	"github.com/obtusenet/populi/internal/content"
	"github.com/obtusenet/populi/internal/signet"
)

// The administration panel (populi(8), ADMINISTRATION), under
// <service>/admin/: the members, their levels, adding one, the accounts
// that asked to be deleted, and removing a record.  Its users are the
// editors, signed in to the editors' signet, whose session carries the
// claim members: admin; the members' signet has no say in it.

//go:embed admin
var adminFiles embed.FS

// AdminClaim is the claim, and its value, that opens the panel.
const (
	AdminClaim = "members"
	AdminValue = "admin"
)

// APIKey reads the key of populi' client of the editors' signet.
func (a Admin) APIKey() (string, error) {
	key, err := content.ReadKeyFile("admin.api_key_file", a.APIKeyFile)
	if err != nil {
		return "", err
	}
	return key, nil
}

// isAdmin says whether a session's claims open the panel: members is
// "admin", or a list holding it.
func isAdmin(claims map[string]any) bool {
	switch v := claims[AdminClaim].(type) {
	case string:
		return v == AdminValue
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok && s == AdminValue {
				return true
			}
		}
	}
	return false
}

const adminCSP = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"

// adminRoute answers a request under <service>/admin/.
func (s *Service) adminRoute(w http.ResponseWriter, r *http.Request, site Site, rest string) {
	if s.Admins == nil {
		http.NotFound(w, r)
		return
	}
	who, ok := s.admin(w, r, site, strings.HasPrefix(rest, "api/"))
	if !ok {
		return
	}
	switch {
	case rest == "" || rest == "index.html" || rest == "admin.js" || rest == "admin.css":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := rest
		if name == "" {
			name = "index.html"
		}
		b, err := adminFiles.ReadFile("admin/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if name == "index.html" && s.AppsBar != "" {
			// The editor's apps bar; the path is checked in the
			// configuration, so it is safe in the attribute.
			b = bytes.Replace(b, []byte("</head>"),
				[]byte(`<script src="`+s.AppsBar+`" defer></script>`+"\n</head>"), 1)
		}
		h := w.Header()
		h.Set("Content-Security-Policy", adminCSP)
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Type", types["."+name[strings.LastIndex(name, ".")+1:]])
		w.Write(b)
	case rest == "api/members" && r.Method == http.MethodGet:
		s.adminList(w, r, site, who)
	case rest == "api/mail" && r.Method == http.MethodGet:
		s.adminMail(w, r)
	case rest == "api/payments" && r.Method == http.MethodGet:
		s.adminPayments(w, r)
	case strings.HasPrefix(rest, "api/") && r.Method == http.MethodPost:
		if msg := sameSiteJSON(r); msg != "" {
			writeErr(w, http.StatusForbidden, msg)
			return
		}
		s.adminChange(w, r, site, who, strings.TrimPrefix(rest, "api/"))
	case strings.HasPrefix(rest, "api/"):
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	default:
		http.NotFound(w, r)
	}
}

// admin answers the administrator signed in to the editors' signet, or
// writes why there is none: the panel's page sends one who is not
// signed in to the editors' sign-in; its API answers 401.  A session
// without the claim is 403.
func (s *Service) admin(w http.ResponseWriter, r *http.Request, site Site, api bool) (string, bool) {
	sess, err := s.Admins.Validate(r)
	switch {
	case errors.Is(err, signet.ErrNoCookie), errors.Is(err, signet.ErrInvalid):
		if api {
			writeErr(w, http.StatusUnauthorized, "not signed in")
		} else {
			back := strings.TrimRight(site.Membership.Service, "/") + "/admin/"
			http.Redirect(w, r, s.AdminLogin+"?referrer="+url.QueryEscape(back), http.StatusFound)
		}
		return "", false
	case err != nil:
		s.logf("populi: the editors' signet: %v", err)
		if api {
			writeErr(w, http.StatusServiceUnavailable, "the editors' signet cannot answer now")
		} else {
			http.Error(w, "the editors' signet cannot answer now", http.StatusServiceUnavailable)
		}
		return "", false
	}
	if !isAdmin(sess.Claims) {
		s.logf("populi: %s opened the members' administration without the claim members: admin", sess.User)
		if api {
			writeErr(w, http.StatusForbidden, "this account may not manage the members")
		} else {
			http.Error(w, "This account may not manage the members: it needs the claim members: admin in the editors' signet.", http.StatusForbidden)
		}
		return "", false
	}
	return sess.User, true
}

type adminMember struct {
	Email        string `json:"email"`
	Name         string `json:"name"`
	Level        string `json:"level"`
	State        string `json:"state"`
	Since        string `json:"since"`
	LastSeen     string `json:"last_seen,omitempty"`
	Mail         bool   `json:"mail"`
	MailState    string `json:"mail_state"` // ok, bounced, complained
	MailStateAt  string `json:"mail_state_at,omitempty"`
	License      string `json:"license"` // accepted, declined, old (an earlier version), or ""
	DeleteAsked  string `json:"delete_asked,omitempty"`
	LevelMissing bool   `json:"level_missing,omitempty"`
	// Reads is the level the member reads as now (LevelOf); Grant the
	// paid level an administrator gave, by whom and when; Payment what
	// the provider says of their subscription.
	Reads   string      `json:"reads"`
	Grant   string      `json:"grant,omitempty"`
	GrantBy string      `json:"grant_by,omitempty"`
	GrantAt string      `json:"grant_at,omitempty"`
	Payment *paymentOut `json:"payment,omitempty"`
	// PaymentURL is the member's customer on the provider's site.
	PaymentURL string `json:"payment_url,omitempty"`
}

func (s *Service) adminList(w http.ResponseWriter, r *http.Request, site Site, who string) {
	list, err := s.Store.List(r.Context())
	if err != nil {
		s.logf("populi: database: %v", err)
		writeErr(w, http.StatusServiceUnavailable, "the member database cannot answer now")
		return
	}
	version := ""
	if site.Membership.License != "" {
		if version, err = s.licenseVersion(site); err != nil {
			s.logf("populi: the license page: %v", err)
		}
	}
	out := []adminMember{}
	for _, m := range list {
		a := adminMember{Email: m.Email, Name: m.Name, Level: m.Level, State: m.State, Since: stamp(m.CreatedAt), Mail: m.MailPosts,
			MailState: m.MailState}
		if m.MailState != MailOK && !m.MailStateAt.IsZero() {
			a.MailStateAt = stamp(m.MailStateAt)
		}
		if !m.LastSeenAt.IsZero() {
			a.LastSeen = stamp(m.LastSeenAt)
		}
		if !m.DeleteAt.IsZero() {
			a.DeleteAsked = stamp(m.DeleteAt)
		}
		switch {
		case m.LicenseAnswer == LicenseAccepted && version != "" && m.LicenseVersion != version:
			a.License = "old"
		default:
			a.License = m.LicenseAnswer
		}
		if _, ok := site.Level(m.Level); !ok {
			a.LevelMissing = true
		}
		a.Reads = site.LevelOf(m, s.now(), GraceOf(s.Payment))
		a.Payment = paymentOf(m.Billing)
		if s.PayProvider != nil && m.Billing.Provider == s.PayProvider.Name() && m.Billing.Customer != "" {
			a.PaymentURL = s.PayProvider.CustomerURL(m.Billing.Customer)
		}
		if m.Grant.Level != "" {
			a.Grant, a.GrantBy, a.GrantAt = m.Grant.Level, m.Grant.By, stamp(m.Grant.At)
		}
		out = append(out, a)
	}
	levels := []levelOut{}
	for _, l := range site.Access {
		levels = append(levels, levelOut{l.Name, l.Label, l.Paid})
	}
	payments := ""
	if s.PayProvider != nil {
		payments = s.PayProvider.Name()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"site": site.Title, "admin": who, "members": out, "levels": levels,
		"license": site.Membership.License != "", "payments": payments,
	})
}

// adminChange makes one change to one member, and logs who made it.
func (s *Service) adminChange(w http.ResponseWriter, r *http.Request, site Site, who, what string) {
	var in struct {
		Email   string `json:"email"`
		Name    string `json:"name"`
		Level   string `json:"level"`
		Confirm bool   `json:"confirm"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	email := NormalizeEmail(in.Email)
	ctx := r.Context()
	var err error
	switch what {
	case "add":
		if a, perr := mail.ParseAddress(email); perr != nil || a.Address != email || a.Name != "" {
			writeErr(w, http.StatusBadRequest, "give the member's email address, as their signet account has it")
			return
		}
		name, problem := checkName(in.Name)
		if problem != "" {
			writeErr(w, http.StatusBadRequest, problem)
			return
		}
		if _, ok := site.Level(in.Level); !ok {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("%q is not a level of this site", in.Level))
			return
		}
		_, err = s.Store.Create(ctx, Member{Email: email, Name: name, Level: in.Level}, s.now())
		if errors.Is(err, ErrExists) {
			writeErr(w, http.StatusConflict, email+" is a member already")
			return
		}
		// A paid level given by the administrator is a grant.
		if l, _ := site.Level(in.Level); err == nil && l.Paid {
			err = s.Store.SetGrant(ctx, email, in.Level, who, s.now())
		}
	case "level":
		l, ok := site.Level(in.Level)
		if !ok {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("%q is not a level of this site", in.Level))
			return
		}
		// A paid level is granted, without payment, until the level is
		// set again; an unpaid one is the member's own, and ends a
		// grant.  Neither touches the provider.
		if l.Paid {
			err = s.Store.SetGrant(ctx, email, l.Name, who, s.now())
		} else if err = s.Store.SetLevel(ctx, email, l.Name); err == nil {
			err = s.Store.SetGrant(ctx, email, "", "", s.now())
		}
	case "restore":
		err = s.Store.Restore(ctx, email)
	case "locked":
		err = s.Store.MarkDeleted(ctx, email)
	case "mail-ok":
		// The member says the address works again (a full mailbox
		// emptied, a typo fixed at signet): mail goes to it again, and
		// the provider's own lists follow.
		err = s.Store.ClearMailState(ctx, email, s.now())
		if u, ok := s.Provider.(Unsuppressor); ok && err == nil {
			if uerr := u.Unsuppress(ctx, email); uerr != nil {
				s.logf("populi: admin %s: %s works again, but %s still keeps it off: %v", who, email, s.Provider.Name(), uerr)
			}
		}
	case "remove":
		if !in.Confirm {
			writeErr(w, http.StatusBadRequest, `send "confirm": true to remove a member's record`)
			return
		}
		if m, gerr := s.Store.Get(ctx, email); gerr == nil {
			s.cancelBilling(ctx, m)
		}
		err = s.Store.Remove(ctx, email)
	default:
		writeErr(w, http.StatusNotFound, "no such change")
		return
	}
	switch {
	case errors.Is(err, ErrNoMember):
		writeErr(w, http.StatusNotFound, "no member "+email+" in that state")
		return
	case err != nil:
		s.logf("populi: admin %s: %s %s: %v", who, what, email, err)
		writeErr(w, http.StatusInternalServerError, "the change could not be written")
		return
	}
	s.logf("populi: admin %s: %s %s%s", who, what, email, map[bool]string{true: " to " + in.Level, false: ""}[in.Level != "" && (what == "level" || what == "add")])
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// adminPayments answers the payment provider's latest events, as the
// poller kept them, for the panel's Payments section.
func (s *Service) adminPayments(w http.ResponseWriter, r *http.Request) {
	evs, err := s.Store.PayEvents(r.Context(), 100)
	if err != nil {
		s.logf("populi: database: %v", err)
		writeErr(w, http.StatusServiceUnavailable, "the member database cannot answer now")
		return
	}
	type eventOut struct {
		At     string `json:"at"`
		ID     string `json:"id"`
		Type   string `json:"type"`
		Email  string `json:"email"`
		Detail string `json:"detail"`
	}
	out := []eventOut{}
	for _, e := range evs {
		out = append(out, eventOut{stamp(e.At), e.ID, e.Type, e.Email, e.Detail})
	}
	provider := ""
	if s.PayProvider != nil {
		provider = s.PayProvider.Name()
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": provider, "events": out})
}

// adminMail answers the mail queue's latest messages and the latest
// bounces and complaints, for the panel's Mail section.
func (s *Service) adminMail(w http.ResponseWriter, r *http.Request) {
	msgs, err := s.Store.Messages(r.Context(), 100)
	if err == nil {
		var bounces []BounceRecord
		bounces, err = s.Store.Bounces(r.Context(), 50)
		if err == nil {
			type msgOut struct {
				Slug     string `json:"slug"`
				Title    string `json:"title"`
				Email    string `json:"email"`
				State    string `json:"state"`
				Attempts int    `json:"attempts"`
				Provider string `json:"provider"`
				Error    string `json:"error,omitempty"`
				Queued   string `json:"queued"`
				Sent     string `json:"sent,omitempty"`
			}
			type bounceOut struct {
				At     string `json:"at"`
				Email  string `json:"email"`
				Kind   string `json:"kind"`
				Source string `json:"source"`
				Detail string `json:"detail"`
			}
			mo := []msgOut{}
			for _, m := range msgs {
				o := msgOut{m.Slug, m.Title, m.Email, m.State, m.Attempts, m.Provider, m.Error, stamp(m.Queued), ""}
				if !m.Sent.IsZero() {
					o.Sent = stamp(m.Sent)
				}
				mo = append(mo, o)
			}
			bo := []bounceOut{}
			for _, b := range bounces {
				bo = append(bo, bounceOut{stamp(b.At), b.Email, b.Kind, b.Source, b.Detail})
			}
			provider := ""
			if s.Provider != nil {
				provider = s.Provider.Name()
			}
			writeJSON(w, http.StatusOK, map[string]any{"provider": provider, "messages": mo, "bounces": bo})
			return
		}
	}
	s.logf("populi: database: %v", err)
	writeErr(w, http.StatusServiceUnavailable, "the member database cannot answer now")
}
