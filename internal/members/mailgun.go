// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/obtusenet/populi/internal/content"
	"github.com/obtusenet/populi/internal/version"
)

// The mailgun provider (populi-mailgun(7)): Mailgun's HTTP API.
// A message is sent as populi built it (POST
// /v3/<domain>/messages.mime), with tracking off unless asked for, and
// its token as the variable scribe-token, which Mailgun gives back in
// its events.  What became of the mail is read from Mailgun's event log
// (GET /v3/<domain>/events) on a timer: a permanent failure is a hard
// bounce, a complaint a complaint, an unsubscribe at Mailgun (its own
// unsubscribe is best left off) as a complaint too.  A member who turns
// mail on again is taken off Mailgun's bounces, complaints and
// unsubscribes.

// Mailgun is the mail.mailgun section of the configuration.
type Mailgun struct {
	// Domain is the sending domain at Mailgun.
	Domain string `yaml:"domain"`
	// Region is where the domain is: us (the default) or eu.
	Region string `yaml:"region,omitempty"`
	// APIKeyFile holds the API key; one others can read is refused.
	APIKeyFile string `yaml:"api_key_file"`
	// Tracking turns Mailgun's open and click tracking on; off by
	// default.
	Tracking bool `yaml:"tracking,omitempty"`
	// TestMode has Mailgun take the messages and not deliver them
	// (o:testmode).  Mailgun charges for them all the same.
	TestMode bool `yaml:"test_mode,omitempty"`
	// Poll is how often the event log is read; 10 minutes when not
	// given.  It must be shorter than the plan's event retention.
	Poll time.Duration `yaml:"poll,omitempty"`
	// APIURL is the API's address, in place of the region's; for a
	// region populi does not know, or a test.
	APIURL string `yaml:"api_url,omitempty"`
}

// The regions' API addresses.
var mailgunRegions = map[string]string{
	"us": "https://api.mailgun.net",
	"eu": "https://api.eu.mailgun.net",
}

// DefaultMailgunPoll is how often Mailgun's event log is read.
const DefaultMailgunPoll = 10 * time.Minute

// mailgunSettle is how far back each read of the event log starts
// again: Mailgun says an event may be stored late, so the last half
// hour is read again each time (one read twice is kept once).
const mailgunSettle = 30 * time.Minute

func (m *Mailgun) check() error {
	switch {
	case m == nil:
		return errors.New("mail.provider mailgun needs mail.mailgun: domain and api_key_file")
	case m.Domain == "" || strings.ContainsAny(m.Domain, "/ @"):
		return fmt.Errorf("mail.mailgun.domain %q: the sending domain at Mailgun", m.Domain)
	case m.APIKeyFile == "":
		return errors.New("mail.mailgun.api_key_file is required")
	case m.Poll < 0:
		return errors.New("mail.mailgun.poll cannot be negative")
	}
	if m.APIURL == "" {
		if _, ok := mailgunRegions[m.region()]; !ok {
			return fmt.Errorf("mail.mailgun.region %q: us or eu (or give api_url)", m.Region)
		}
	} else if u, err := url.Parse(m.APIURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("mail.mailgun.api_url %q: an http or https address", m.APIURL)
	}
	return nil
}

func (m *Mailgun) region() string {
	if m.Region == "" {
		return "us"
	}
	return strings.ToLower(m.Region)
}

func (m *Mailgun) base() string {
	if m.APIURL != "" {
		return strings.TrimRight(m.APIURL, "/")
	}
	return mailgunRegions[m.region()]
}

// PollEvery is how often the event log is read.
func (m *Mailgun) PollEvery() time.Duration {
	if m.Poll == 0 {
		return DefaultMailgunPoll
	}
	return m.Poll
}

func init() {
	registerProvider("mailgun", func(m Mail) (Provider, error) {
		if err := m.Mailgun.check(); err != nil {
			return nil, err
		}
		key, err := content.ReadKeyFile("mail.mailgun.api_key_file", m.Mailgun.APIKeyFile)
		if err != nil {
			return nil, err
		}
		return &mailgunProvider{cfg: *m.Mailgun, key: key, client: &http.Client{Timeout: 30 * time.Second}}, nil
	})
}

type mailgunProvider struct {
	cfg    Mailgun
	key    string
	client *http.Client
}

func (*mailgunProvider) Name() string { return "mailgun" }

func (p *mailgunProvider) do(ctx context.Context, method, u string, body io.Reader, contentType string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth("api", p.key)
	req.Header.Set("User-Agent", "populi/"+version.Version)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return p.client.Do(req)
}

// mailgunError is Mailgun's answer to a request it did not take: a
// status that may pass (a rate limit, 420 or 429; its own failure, 5xx;
// the key refused, 401, which the administrator can fix while the
// message waits) is a TemporaryError.  403 is Mailgun refusing this
// message: a sandbox domain's recipient who is not authorized, a domain
// not allowed to send; sending it again changes nothing.
func mailgunError(what string, res *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	var e struct {
		Message string `json:"message"`
	}
	msg := strings.TrimSpace(string(b))
	if json.Unmarshal(b, &e) == nil && e.Message != "" {
		msg = e.Message
	}
	err := fmt.Errorf("mailgun %s: %s: %s", what, res.Status, oneLineOf(msg))
	switch c := res.StatusCode; {
	case c == 420, c == 429, c >= 500, c == 401:
		return TemporaryError{err}
	}
	return err
}

func (p *mailgunProvider) Send(ctx context.Context, m Outgoing) (string, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	tracking := "no"
	if p.cfg.Tracking {
		tracking = "yes"
	}
	fields := [][2]string{
		{"to", m.To},
		{"o:tracking", tracking},
		{"o:tracking-clicks", tracking},
		{"o:tracking-opens", tracking},
		{"v:scribe-token", m.Token},
	}
	if p.cfg.TestMode {
		fields = append(fields, [2]string{"o:testmode", "yes"})
	}
	for _, f := range fields {
		if err := w.WriteField(f[0], f[1]); err != nil {
			return "", err
		}
	}
	part, err := w.CreateFormFile("message", "message.eml")
	if err != nil {
		return "", err
	}
	if _, err := part.Write(m.Message); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	u := p.cfg.base() + "/v3/" + url.PathEscape(p.cfg.Domain) + "/messages.mime"
	res, err := p.do(ctx, http.MethodPost, u, &body, w.FormDataContentType())
	if err != nil {
		return "", TemporaryError{fmt.Errorf("mailgun: %w", err)}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", mailgunError("send to "+m.To, res)
	}
	var ok struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&ok); err != nil {
		return "", fmt.Errorf("mailgun: an answer that is not JSON: %w", err)
	}
	return strings.Trim(ok.ID, "<>"), nil
}

// mailgunEvent is what populi reads of an event.
type mailgunEvent struct {
	ID             string         `json:"id"`
	Event          string         `json:"event"`
	Timestamp      float64        `json:"timestamp"`
	Severity       string         `json:"severity"`
	Reason         string         `json:"reason"`
	Recipient      string         `json:"recipient"`
	UserVariables  map[string]any `json:"user-variables"`
	DeliveryStatus struct {
		Code        int    `json:"code"`
		Message     string `json:"message"`
		Description string `json:"description"`
	} `json:"delivery-status"`
}

type mailgunPage struct {
	Items  []mailgunEvent `json:"items"`
	Paging struct {
		Next string `json:"next"`
	} `json:"paging"`
}

// maxEventPages bounds one read of the event log.
const maxEventPages = 50

// Events reads the event log from the cursor (the time, in epoch
// seconds, read up to) less mailgunSettle, oldest first, page by page,
// and answers the failures, complaints and unsubscribes in it, and the
// next cursor.
func (p *mailgunProvider) Events(ctx context.Context, cursor string) ([]MailEvent, string, error) {
	now := time.Now()
	since := now.Add(-24 * time.Hour)
	if c, err := strconv.ParseFloat(cursor, 64); err == nil && c > 0 {
		since = time.Unix(0, int64(c*1e9)).Add(-mailgunSettle)
	}
	q := url.Values{}
	q.Set("begin", strconv.FormatInt(since.Unix(), 10))
	q.Set("ascending", "yes")
	q.Set("limit", "300")
	q.Set("event", "failed OR complained OR unsubscribed")
	next := p.cfg.base() + "/v3/" + url.PathEscape(p.cfg.Domain) + "/events?" + q.Encode()
	var out []MailEvent
	latest := since
	for i := 0; i < maxEventPages && next != ""; i++ {
		res, err := p.do(ctx, http.MethodGet, next, nil, "")
		if err != nil {
			return out, cursor, fmt.Errorf("mailgun events: %w", err)
		}
		if res.StatusCode != http.StatusOK {
			err := mailgunError("events", res)
			res.Body.Close()
			return out, cursor, err
		}
		var page mailgunPage
		err = json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&page)
		res.Body.Close()
		if err != nil {
			return out, cursor, fmt.Errorf("mailgun events: %w", err)
		}
		if len(page.Items) == 0 {
			break
		}
		for _, e := range page.Items {
			at := time.Unix(0, int64(e.Timestamp*1e9))
			if at.After(latest) {
				latest = at
			}
			if ev, ok := e.mailEvent(at); ok {
				out = append(out, ev)
			}
		}
		next = page.Paging.Next
	}
	// A read that found nothing new still moves on, to half an hour
	// ago: the next starts half an hour before that, which catches
	// what is stored late, without reading the same day over and over.
	if settled := now.Add(-mailgunSettle); latest.Before(settled) {
		latest = settled
	}
	// Never past the present.
	if latest.After(now) {
		latest = now
	}
	return out, strconv.FormatFloat(float64(latest.UnixNano())/1e9, 'f', 3, 64), nil
}

// mailEvent is what an event says of a member's address.
func (e mailgunEvent) mailEvent(at time.Time) (MailEvent, bool) {
	ev := MailEvent{ID: "mailgun:" + e.ID, At: at, Email: e.Recipient}
	if t, ok := e.UserVariables["scribe-token"].(string); ok {
		ev.Token = t
	}
	detail := strings.TrimSpace(strings.Join([]string{
		e.Reason, e.DeliveryStatus.Description, e.DeliveryStatus.Message}, " "))
	if e.DeliveryStatus.Code != 0 {
		detail = strconv.Itoa(e.DeliveryStatus.Code) + " " + detail
	}
	switch {
	case e.Event == "failed" && e.Severity == "permanent":
		ev.Kind, ev.Detail = BounceHard, oneLineOf(detail)
	case e.Event == "complained":
		ev.Kind, ev.Detail = BounceComplaint, "a spam complaint, through Mailgun"
	case e.Event == "unsubscribed":
		ev.Kind, ev.Detail = BounceComplaint, "unsubscribed at Mailgun"
	default:
		// A temporary failure: Mailgun tries again itself, and says
		// so with a permanent one when it gives up.
		return ev, false
	}
	return ev, ev.Email != "" && e.ID != ""
}

// Unsuppress takes the address off Mailgun's bounces, complaints and
// unsubscribes, where it is (a list it is not on answers 404).
func (p *mailgunProvider) Unsuppress(ctx context.Context, email string) error {
	for _, list := range []string{"bounces", "complaints", "unsubscribes"} {
		u := p.cfg.base() + "/v3/" + url.PathEscape(p.cfg.Domain) + "/" + list + "/" + url.PathEscape(email)
		res, err := p.do(ctx, http.MethodDelete, u, nil, "")
		if err != nil {
			return fmt.Errorf("mailgun %s: %w", list, err)
		}
		if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusNotFound {
			err := mailgunError("taking "+email+" off "+list, res)
			res.Body.Close()
			return err
		}
		res.Body.Close()
	}
	return nil
}

// PollEvery is how often the service reads the event log.
func (p *mailgunProvider) PollEvery() time.Duration { return p.cfg.PollEvery() }
