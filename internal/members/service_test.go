// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/obtusenet/populi/internal/signet"
)

const testSite = "title: T\nbase_url: https://site.test\n"

// testAddon and testSettings are the site's membership: the add-on's
// addon.yaml and membership.yaml.
const testAddon = `contract: 1
restricted: {dir: members}
pages:
  - {role: signin, slug: signin}
  - {role: signout, slug: signout}
  - {role: manage, slug: account}
  - {role: subscribe, slug: subscribe}
  - {role: license, slug: terms}
data: membership.yaml
`

const testSettings = `levels:
  - name: basic
    label: Basic
  - name: vip
    label: VIP
    includes: [basic]
    paid: yes
addons:
  - name: comments
    label: Comments
    settings: /scholia/api/settings
`

func license(updated string) string {
	return "---\ntitle: Terms\npublished: true\nupdated: " + updated + "\n---\n\nBe kind.\n"
}

// harness is a site, its built tree, a member database and a stub of
// the members' signet: the cookie "m" is the session of the account
// whose address the stub's map gives.
type harness struct {
	t        *testing.T
	content  string
	svc      *Service
	srv      *httptest.Server
	sessions map[string]string // cookie value → account
	signetUp bool
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, sessions: map[string]string{}, signetUp: true}
	h.content = t.TempDir()
	out := t.TempDir()
	files := map[string]string{
		filepath.Join(h.content, "site.yaml"):                       testSite,
		filepath.Join(h.content, "addons", AddonName, "addon.yaml"): testAddon,
		filepath.Join(h.content, "addons", AddonName, SettingsFile): testSettings,
		filepath.Join(h.content, "pages", "terms.md"):               license("2026-11-01T10:00:00Z"),
		// The build's members' directory: club is for basic, gold for
		// vip, and the access file says so.
		filepath.Join(out, "members", ".access.json"):            `{"club":["basic"],"gold":["vip"],"odd":["basic"]}`,
		filepath.Join(out, "members", "club.html"):               "BASIC CLUB",
		filepath.Join(out, "members", "assets", "club", "a.svg"): "<svg/>",
		filepath.Join(out, "members", "gold.html"):               "VIP GOLD",
		filepath.Join(out, "members", "stray.html"):              "NOT IN THE ACCESS FILE",
		filepath.Join(out, "members", "odd name.html"):           "ODD",
		filepath.Join(out, "index.html"):                         "PUBLIC INDEX",
	}
	for p, body := range files {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.signetUp {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if r.Header.Get("X-API-Key") != "sk_test" {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"valid":false,"error":"invalid API key"}`)
			return
		}
		var in struct{ Cookie string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		user, ok := h.sessions[strings.TrimPrefix(in.Cookie, "snfmember=")]
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"valid":false,"error":"session not found"}`)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"valid": true, "user": user, "method": "password", "claims": map[string]any{}})
	}))
	t.Cleanup(stub.Close)
	store, err := Open(filepath.Join(t.TempDir(), "db", "members.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	h.svc = &Service{
		Content: h.content, Out: out, Store: store,
		// No cache: the stub's answers change within a test.
		Signet: signet.New(stub.URL, "snfmember", "sk_test", time.Second, 0, true),
	}
	h.srv = httptest.NewServer(h.svc)
	t.Cleanup(h.srv.Close)
	return h
}

// req makes a request as the session cookie (empty: none), not
// following redirects.
func (h *harness) req(method, path, cookie string, body any, hdr map[string]string) *http.Response {
	h.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		raw, _ := json.Marshal(b)
		rd = strings.NewReader(string(raw))
	}
	r, err := http.NewRequest(method, h.srv.URL+path, rd)
	if err != nil {
		h.t.Fatal(err)
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		r.AddCookie(&http.Cookie{Name: "snfmember", Value: cookie})
	}
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(r)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { res.Body.Close() })
	return res
}

func readAll(res *http.Response) string {
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

func (h *harness) check(cookie, uri string) int {
	h.t.Helper()
	return h.req("GET", "/membership/check", cookie, nil, map[string]string{"X-Forwarded-Uri": uri}).StatusCode
}

func (h *harness) me(cookie string) map[string]any {
	h.t.Helper()
	res := h.req("GET", "/membership/api/me", cookie, nil, nil)
	if res.StatusCode != 200 {
		h.t.Fatalf("me: %d %s", res.StatusCode, readAll(res))
	}
	var out map[string]any
	json.NewDecoder(res.Body).Decode(&out)
	return out
}

const termsV1 = "2026-11-01T10:00:00Z"

// member signs up the account of a session at a level, accepting the
// current license.
func (h *harness) member(cookie, account, level string) {
	h.t.Helper()
	h.sessions[cookie] = account
	res := h.req("POST", "/membership/api/signup", cookie, map[string]any{"name": "N " + account, "level": level, "license": termsV1}, nil)
	if res.StatusCode != 200 {
		h.t.Fatalf("signup %s: %d %s", account, res.StatusCode, readAll(res))
	}
	// A paid level is given by the administrator: no payment here.
	if l, _ := h.site().Level(level); l.Paid {
		if err := h.svc.Store.SetGrant(context.Background(), account, level, "admin@example.com", time.Now()); err != nil {
			h.t.Fatal(err)
		}
	}
}

func (h *harness) site() Site {
	h.t.Helper()
	site, err := LoadSite(h.content)
	if err != nil {
		h.t.Fatal(err)
	}
	return site
}

func TestCheck(t *testing.T) {
	h := newHarness(t)
	h.member("b", "Basic@Example.com", "basic")
	h.member("v", "vip@example.com", "vip")
	h.sessions["x"] = "stranger@example.com"

	for _, c := range []struct {
		name, cookie, uri string
		want              int
	}{
		{"no session", "", "/members/club.html", 401},
		{"a session signet does not know", "forged", "/members/club.html", 401},
		{"signed in, not a member", "x", "/members/club.html", 403},
		{"basic opens basic", "b", "/members/club.html", 200},
		// No page's, and not in the site: the web server answers 404.
		{"the directory itself", "b", "/members/", 200},
		{"a page that is not there", "b", "/members/no.html", 200},
		{"a page's file", "b", "/members/assets/club/a.svg", 200},
		{"a file of a page above the level", "b", "/members/assets/gold/x.png", 403},
		// No page's, but in the site, or not a name the builder writes:
		// nothing opens.
		{"a file in no page's", "b", "/members/stray.html", 403},
		{"the access file", "b", "/members/.access.json", 403},
		{"a path climbing out", "b", "/members/../members/gold.html", 403},
		{"basic does not open vip", "b", "/members/gold.html", 403},
		{"vip opens vip", "v", "/members/gold.html", 200},
		{"vip opens basic, which it includes", "v", "/members/club.html?x=1", 200},
		{"a path outside the members' directory", "b", "/hello.html", 400},
		{"no path", "b", "", 400},
	} {
		if got := h.check(c.cookie, c.uri); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}

	// The account's address, as signet gives it, is the member's,
	// whatever its case.
	m, err := h.svc.Store.Get(context.Background(), "basic@example.com")
	if err != nil || m.Level != "basic" || m.LastSeenAt.IsZero() {
		t.Errorf("member = %+v, %v", m, err)
	}

	// Signet down, or refusing populi' key: nothing opens.
	h.signetUp = false
	if got := h.check("b", "/members/club.html"); got != 503 {
		t.Errorf("signet down: %d, want 503", got)
	}
}

// A changed license closes the levels to a member until they accept it
// again; a declined one closes them too.
func TestCheckLicense(t *testing.T) {
	h := newHarness(t)
	h.member("b", "b@example.com", "basic")
	if got := h.check("b", "/members/club.html"); got != 200 {
		t.Fatalf("before the change: %d", got)
	}
	const termsV2 = "2026-12-01T09:00:00Z"
	os.WriteFile(filepath.Join(h.content, "pages", "terms.md"), []byte(license(termsV2)), 0o644)
	if got := h.check("b", "/members/club.html"); got != 403 {
		t.Errorf("a changed license, not accepted: %d, want 403", got)
	}
	me := h.me("b")
	if mm := me["member"].(map[string]any); mm["license"] != false {
		t.Errorf("me: %v", me)
	}
	if lic := me["license"].(map[string]any); lic["version"] != termsV2 || lic["url"] != "/terms.html" {
		t.Errorf("me license: %v", lic)
	}
	// An answer to the version the page showed before is refused.
	if res := h.req("POST", "/membership/api/license", "b", map[string]any{"version": termsV1, "accept": true}, nil); res.StatusCode != 409 {
		t.Errorf("a stale version: %d", res.StatusCode)
	}
	if res := h.req("POST", "/membership/api/license", "b", map[string]any{"version": termsV2, "accept": true}, nil); res.StatusCode != 200 {
		t.Fatalf("accept: %d %s", res.StatusCode, readAll(res))
	}
	if got := h.check("b", "/members/club.html"); got != 200 {
		t.Errorf("accepted: %d, want 200", got)
	}
	h.req("POST", "/membership/api/license", "b", map[string]any{"version": termsV2, "accept": false}, nil)
	if got := h.check("b", "/members/club.html"); got != 403 {
		t.Errorf("declined: %d, want 403", got)
	}
	if mm := h.me("b")["member"].(map[string]any); mm["license_declined"] != true {
		t.Errorf("me after declining: %v", mm)
	}
}

func TestSignup(t *testing.T) {
	h := newHarness(t)
	signup := func(cookie string, body map[string]any) (int, string) {
		res := h.req("POST", "/membership/api/signup", cookie, body, nil)
		return res.StatusCode, readAll(res)
	}
	if code, _ := signup("", map[string]any{"name": "A", "level": "basic", "license": termsV1}); code != 401 {
		t.Errorf("no session: %d", code)
	}
	h.sessions["a"] = "a@example.com"
	for _, c := range []struct {
		name string
		body map[string]any
		code int
		says string
	}{
		{"no name", map[string]any{"name": "  ", "level": "basic", "license": termsV1}, 400, "give your name"},
		{"a name of two lines", map[string]any{"name": "A\nB", "level": "basic", "license": termsV1}, 400, "one line"},
		{"no such level", map[string]any{"name": "A", "level": "gold", "license": termsV1}, 400, "not a level"},
		{"the license not accepted", map[string]any{"name": "A", "level": "basic"}, 409, "accept the license"},
		{"an unknown field", map[string]any{"name": "A", "level": "basic", "license": termsV1, "admin": true}, 400, "unknown field"},
	} {
		if code, body := signup("a", c.body); code != c.code || !strings.Contains(body, c.says) {
			t.Errorf("%s: %d %s, want %d saying %q", c.name, code, body, c.code, c.says)
		}
	}
	// A paid level can be chosen, but is not theirs until paid for:
	// with no payment provider and no free level, they read as nothing.
	if code, body := signup("a", map[string]any{"name": " Ann ", "level": "vip", "license": termsV1, "mail": true}); code != 200 ||
		!strings.Contains(body, `"level":""`) || !strings.Contains(body, `"pay":false`) {
		t.Fatalf("signup: %d %s", code, body)
	}
	if code, _ := signup("a", map[string]any{"name": "Ann", "level": "basic", "license": termsV1}); code != 409 {
		t.Errorf("twice: %d", code)
	}
	me := h.me("a")
	mm, _ := me["member"].(map[string]any)
	if me["signed_in"] != true || me["email"] != "a@example.com" || mm["name"] != "Ann" || mm["level"] != "" || mm["chosen"] != "vip" ||
		mm["state"] != "active" || mm["mail"] != true || mm["license"] != true {
		t.Errorf("me = %v", me)
	}
	if lv := me["levels"].([]any); len(lv) != 2 || lv[1].(map[string]any)["paid"] != true {
		t.Errorf("levels = %v", lv)
	}
	m, _ := h.svc.Store.Get(context.Background(), "a@example.com")
	if len(m.UnsubscribeKey) != 64 {
		t.Errorf("mail on, and the key is %q", m.UnsubscribeKey)
	}
}

func TestMeWithoutASession(t *testing.T) {
	h := newHarness(t)
	me := h.me("")
	if me["signed_in"] != false || me["member"] != nil || len(me["levels"].([]any)) != 2 || me["license"] == nil {
		t.Errorf("me = %v", me)
	}
	h.sessions["x"] = "x@example.com"
	if me := h.me("x"); me["signed_in"] != true || me["member"] != nil {
		t.Errorf("signed in, not a member: %v", me)
	}
}

func TestMailAndUnsubscribe(t *testing.T) {
	h := newHarness(t)
	h.member("b", "b@example.com", "basic")
	if res := h.req("POST", "/membership/api/mail", "b", map[string]any{"on": true}, nil); res.StatusCode != 200 {
		t.Fatalf("mail on: %d", res.StatusCode)
	}
	m, _ := h.svc.Store.Get(context.Background(), "b@example.com")
	key := m.UnsubscribeKey
	if !m.MailPosts || len(key) != 64 {
		t.Fatalf("member = %+v", m)
	}
	// Off and on again keeps the key, so the links in mail sent before
	// still work.
	h.req("POST", "/membership/api/mail", "b", map[string]any{"on": false}, nil)
	h.req("POST", "/membership/api/mail", "b", map[string]any{"on": true}, nil)
	if m, _ := h.svc.Store.Get(context.Background(), "b@example.com"); m.UnsubscribeKey != key || !m.MailPosts {
		t.Errorf("the key changed: %+v", m)
	}

	// Opening the link unsubscribes nobody: it shows a button.
	res := h.req("GET", "/membership/unsubscribe?key="+key, "", nil, nil)
	page := readAll(res)
	if res.StatusCode != 200 || !strings.Contains(page, `<form method="post">`) || !strings.Contains(page, key) ||
		!strings.Contains(res.Header.Get("Content-Security-Policy"), "default-src 'none'") {
		t.Errorf("the page: %d %s", res.StatusCode, page)
	}
	if m, _ := h.svc.Store.Get(context.Background(), "b@example.com"); !m.MailPosts {
		t.Error("opening the link unsubscribed")
	}
	// The button, with no session.
	res = h.req("POST", "/membership/unsubscribe", "", "key="+key, map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if res.StatusCode != 200 || !strings.Contains(readAll(res), "No more mail") {
		t.Errorf("the button: %d", res.StatusCode)
	}
	if m, _ := h.svc.Store.Get(context.Background(), "b@example.com"); m.MailPosts {
		t.Error("still subscribed")
	}
	// A mail program's one click (RFC 8058): the key in the link.
	h.req("POST", "/membership/api/mail", "b", map[string]any{"on": true}, nil)
	res = h.req("POST", "/membership/unsubscribe?key="+url.QueryEscape(key), "", "List-Unsubscribe=One-Click",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if res.StatusCode != 200 {
		t.Errorf("one click: %d", res.StatusCode)
	}
	if m, _ := h.svc.Store.Get(context.Background(), "b@example.com"); m.MailPosts {
		t.Error("one click left the mail on")
	}
	for _, k := range []string{"", "nope", key + "0"} {
		if res := h.req("GET", "/membership/unsubscribe?key="+k, "", nil, nil); res.StatusCode != 404 {
			t.Errorf("key %q: %d", k, res.StatusCode)
		}
	}
}

func TestDeleteRequest(t *testing.T) {
	h := newHarness(t)
	h.member("b", "b@example.com", "basic")
	h.req("POST", "/membership/api/mail", "b", map[string]any{"on": true}, nil)
	if res := h.req("POST", "/membership/api/delete", "b", map[string]any{}, nil); res.StatusCode != 400 {
		t.Errorf("without confirm: %d", res.StatusCode)
	}
	if res := h.req("POST", "/membership/api/delete", "b", map[string]any{"confirm": true}, nil); res.StatusCode != 200 {
		t.Fatalf("delete: %d %s", res.StatusCode, readAll(res))
	}
	m, _ := h.svc.Store.Get(context.Background(), "b@example.com")
	if m.State != StateDeleting || m.MailPosts || m.DeleteAt.IsZero() {
		t.Errorf("member = %+v", m)
	}
	if got := h.check("b", "/members/club.html"); got != 403 {
		t.Errorf("asked to be deleted, and opens basic: %d", got)
	}
	// Nothing more can be changed, and signing up again is refused.
	if res := h.req("POST", "/membership/api/mail", "b", map[string]any{"on": true}, nil); res.StatusCode != 404 {
		t.Errorf("mail on after deleting: %d", res.StatusCode)
	}
	if res := h.req("POST", "/membership/api/signup", "b", map[string]any{"name": "B", "level": "basic", "license": termsV1}, nil); res.StatusCode != 409 {
		t.Errorf("signup after deleting: %d", res.StatusCode)
	}
}

// A change must come from the site, as JSON.
func TestChangesFromAnotherSiteAreRefused(t *testing.T) {
	h := newHarness(t)
	h.member("b", "b@example.com", "basic")
	for name, hdr := range map[string]map[string]string{
		"another origin":   {"Origin": "https://evil.test"},
		"another site":     {"Sec-Fetch-Site": "cross-site"},
		"a form, not JSON": {"Content-Type": "application/x-www-form-urlencoded"},
		"text, not JSON":   {"Content-Type": "text/plain"},
	} {
		if res := h.req("POST", "/membership/api/mail", "b", map[string]any{"on": true}, hdr); res.StatusCode != 403 {
			t.Errorf("%s: %d, want 403", name, res.StatusCode)
		}
	}
	if m, _ := h.svc.Store.Get(context.Background(), "b@example.com"); m.MailPosts {
		t.Error("a refused change was made")
	}
}

// For a web server that cannot ask: the members' files, to members
// whose level reaches their page, with the headers the gate gave.
func TestLevelFiles(t *testing.T) {
	h := newHarness(t)
	h.member("b", "b@example.com", "basic")

	res := h.req("GET", "/members/club.html", "", nil, nil)
	if res.StatusCode != 302 || res.Header.Get("Location") != "/signin.html?referrer=%2Fmembers%2Fclub.html" {
		t.Errorf("no session: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	res = h.req("GET", "/members/gold.html", "b", nil, nil)
	if res.StatusCode != 302 || res.Header.Get("Location") != "/subscribe.html?referrer=%2Fmembers%2Fgold.html" {
		t.Errorf("without the level: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	res = h.req("GET", "/members/club.html", "b", nil, nil)
	if body := readAll(res); res.StatusCode != 200 || body != "BASIC CLUB" ||
		res.Header.Get("Content-Type") != "text/html; charset=utf-8" || res.Header.Get("Vary") != "Cookie" ||
		res.Header.Get("Cache-Control") != "private, max-age=300" || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("a member's page: %d %q %v", res.StatusCode, body, res.Header)
	}
	// The directory has no front page: the site's lists its pages.
	for _, p := range []string{"/members", "/members/"} {
		if res := h.req("GET", p, "b", nil, nil); res.StatusCode != 302 || res.Header.Get("Location") != "/" {
			t.Errorf("%s: %d %q", p, res.StatusCode, res.Header.Get("Location"))
		}
	}
	if res := h.req("GET", "/members/assets/club/a.svg", "b", nil, nil); !strings.HasPrefix(res.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("an SVG without the sandbox: %v", res.Header)
	}
	for _, p := range []string{"/members/.access.json", "/members/../members/gold.html", "/members//club.html", "/members/no.html",
		"/members/%2e%2e/index.html", "/members/stray.html", "/members/index.html",
		// There, but not a name the builder writes.
		"/members/odd%20name.html"} {
		if res := h.req("GET", p, "b", nil, nil); res.StatusCode != 404 {
			t.Errorf("%s: %d, want 404", p, res.StatusCode)
		}
	}
	if res := h.req("POST", "/members/club.html", "b", nil, nil); res.StatusCode != 405 {
		t.Errorf("POST: %d", res.StatusCode)
	}
	if res := h.req("GET", "/hello.html", "b", nil, nil); res.StatusCode != 404 {
		t.Errorf("a public page is not the service's: %d", res.StatusCode)
	}
}

// Membership off: nothing is answered, so nothing opens.
func TestMembershipOff(t *testing.T) {
	h := newHarness(t)
	h.member("b", "b@example.com", "basic")
	// Without the add-on's directory the site has no members.
	if err := os.RemoveAll(filepath.Join(h.content, "addons")); err != nil {
		t.Fatal(err)
	}
	if got := h.check("b", "/members/club.html"); got != 503 {
		t.Errorf("check: %d, want 503", got)
	}
	if res := h.req("GET", "/members/club.html", "b", nil, nil); res.StatusCode != 503 {
		t.Errorf("a file: %d, want 503", res.StatusCode)
	}
}

func TestStoreRefusesALaterSchema(t *testing.T) {
	p := filepath.Join(t.TempDir(), "db", "m.db")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	s.db.Exec(`UPDATE members_schema SET version = 99`)
	s.Close()
	if _, err := Open(p); err == nil || !strings.Contains(err.Error(), "later populi") {
		t.Errorf("Open: %v", err)
	}
	// Opened again, a database keeps its members.
	p2 := filepath.Join(t.TempDir(), "db", "m.db")
	s, _ = Open(p2)
	s.Create(context.Background(), Member{Email: "A@x.test", Name: "A", Level: "basic"}, time.Now())
	s.Close()
	s, err = Open(p2)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if m, err := s.Get(context.Background(), "a@x.test"); err != nil || m.Name != "A" || m.State != StateActive {
		t.Errorf("Get: %+v %v", m, err)
	}
}

// Relative paths in the configuration are taken from its directory,
// even when the file itself is named relative to the working directory.
func TestConfigRelativePaths(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "populi.yaml"), []byte("listen: 127.0.0.1:1\ncontent: content\ndatabase: m.db\n"+
		"signet:\n  validate_url: http://x/v\n  api_key_file: key\n  cookie: c\nmail:\n  sendmail: bin/sendmail\n"), 0o644)
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig("populi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(dir)
	for name, got := range map[string]string{"content": c.Content, "database": c.Database, "key": c.Signet.APIKeyFile, "bin/sendmail": c.Mail.Sendmail} {
		if g, _ := filepath.EvalSymlinks(filepath.Dir(got)); !filepath.IsAbs(got) || (name != "bin/sendmail" && g != real) {
			t.Errorf("%s: %q, want it in %s", name, got, dir)
		}
	}
	if _, err := LoadConfig("nope.yaml"); err == nil {
		t.Error("a missing file loaded")
	}
}

// The add-ons' sections are offered to an active member only.
func TestMeAddons(t *testing.T) {
	h := newHarness(t)
	if a := h.me("")["addons"].([]any); len(a) != 0 {
		t.Errorf("signed out: %v", a)
	}
	h.member("b", "b@example.com", "basic")
	a := h.me("b")["addons"].([]any)
	if len(a) != 1 || a[0].(map[string]any)["settings"] != "/scholia/api/settings" || a[0].(map[string]any)["label"] != "Comments" {
		t.Errorf("a member: %v", a)
	}
	h.req("POST", "/membership/api/delete", "b", map[string]any{"confirm": true}, nil)
	if a := h.me("b")["addons"].([]any); len(a) != 0 {
		t.Errorf("asked to be deleted: %v", a)
	}
}

// The example configuration loads as it is.
func TestExampleConfig(t *testing.T) {
	c, err := LoadConfig(filepath.Join("..", "..", "examples", "populi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Admin == nil || c.Mail.From == "" || c.Signet.Cookie == c.Admin.Cookie {
		t.Errorf("config = %+v", c)
	}
}

// The packages' sample, made from the example by
// scripts/sample-config.sh, loads too, with the paths given.
func TestPackageSampleConfig(t *testing.T) {
	out, err := exec.Command("sh", filepath.Join("..", "..", "scripts", "sample-config.sh"),
		"/var/www/run/scribe/members.sock", "/var/www/scribe/content", "/var/www/scribe/members.db", "/etc/populi").Output()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "populi.yaml")
	os.WriteFile(p, out, 0o644)
	c, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "/var/www/run/scribe/members.sock" || c.Database != "/var/www/scribe/members.db" ||
		c.Signet.APIKeyFile != "/etc/populi/signet.key" || c.Admin.APIKeyFile != "/etc/populi/admin.key" {
		t.Errorf("config = %+v", c)
	}
}

func TestStoreMakesItsDirectoryAndRefusesAnOpenOne(t *testing.T) {
	base := t.TempDir()
	// Not there: made, 770 whatever the umask.
	p := filepath.Join(base, "db", "members.db")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if fi, err := os.Stat(filepath.Dir(p)); err != nil || fi.Mode().Perm() != DirMode {
		t.Errorf("the directory: %v %v, want %04o", fi.Mode(), err, DirMode)
	}
	// Open to others: refused, with the remedy.
	open := filepath.Join(base, "open")
	os.Mkdir(open, 0o755)
	os.Chmod(open, 0o755)
	if _, err := Open(filepath.Join(open, "members.db")); err == nil || !strings.Contains(err.Error(), "chmod 770") {
		t.Errorf("an open directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(open, "members.db")); err == nil {
		t.Error("the database was made in an open directory")
	}
	// The group's own, 770 or 750: good.
	os.Chmod(open, 0o750)
	s, err = Open(filepath.Join(open, "members.db"))
	if err != nil {
		t.Fatalf("a 750 directory: %v", err)
	}
	s.Close()
}

// The access file is read again when the build writes a new one: a page
// moved to another level opens to that level's members at once, and a
// site with no file (no members page built yet) opens nothing.
func TestAccessFileChanges(t *testing.T) {
	h := newHarness(t)
	h.member("b", "b@example.com", "basic")
	if got := h.check("b", "/members/gold.html"); got != 403 {
		t.Fatalf("gold for vip: %d, want 403", got)
	}
	p := filepath.Join(h.svc.Out, "members", ".access.json")
	if err := os.WriteFile(p, []byte(`{"club":["basic"],"gold":["basic","vip"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	os.Chtimes(p, later, later)
	if got := h.check("b", "/members/gold.html"); got != 200 {
		t.Errorf("gold for basic too: %d, want 200", got)
	}
	os.Remove(p)
	if got := h.check("b", "/members/club.html"); got != 403 {
		t.Errorf("no access file: %d, want 403", got)
	}
	if res := h.req("GET", "/members/club.html", "b", nil, nil); res.StatusCode != 404 {
		t.Errorf("no access file, the file: %d, want 404", res.StatusCode)
	}
	if err := os.WriteFile(p, []byte(`not json`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := h.check("b", "/members/club.html"); got != 503 {
		t.Errorf("a broken access file: %d, want 503", got)
	}
}
