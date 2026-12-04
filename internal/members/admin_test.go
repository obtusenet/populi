// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/obtusenet/populi/internal/signet"
)

// withAdmins gives the harness a panel, its users in a stub of the
// editors' signet: cookie signetid "boss" has members: admin, "listed"
// has it in a list, "editor" has only a role.
func withAdmins(t *testing.T, h *harness) {
	t.Helper()
	claims := map[string]map[string]any{
		"boss":   {"role": "publisher", "members": "admin"},
		"listed": {"members": []any{"reader", "admin"}},
		"editor": {"role": "publisher"},
	}
	editors := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Cookie string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		who := strings.TrimPrefix(in.Cookie, "signetid=")
		c, ok := claims[who]
		if !ok || r.Header.Get("X-API-Key") != "sk_admin" {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"valid":false,"error":"session not found"}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"valid": true, "user": who + "@editors.test", "claims": c})
	}))
	t.Cleanup(editors.Close)
	h.svc.Admins = signet.New(editors.URL, "signetid", "sk_admin", time.Second, 0, true)
	h.svc.AdminLogin = "/auth/login"
}

// as makes a request with the editors' cookie.
func (h *harness) as(admin, method, path string, body any) *http.Response {
	h.t.Helper()
	hdr := map[string]string{}
	if admin != "" {
		hdr["Cookie"] = "signetid=" + admin
	}
	return h.req(method, path, "", body, hdr)
}

func TestAdminWho(t *testing.T) {
	h := newHarness(t)
	// No admin section: no panel.
	if res := h.as("boss", "GET", "/membership/admin/", nil); res.StatusCode != 404 {
		t.Errorf("no panel: %d", res.StatusCode)
	}
	withAdmins(t, h)
	res := h.as("", "GET", "/membership/admin/", nil)
	if res.StatusCode != 302 || res.Header.Get("Location") != "/auth/login?referrer=%2Fmembership%2Fadmin%2F" {
		t.Errorf("not signed in: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	if res := h.as("", "GET", "/membership/admin/api/members", nil); res.StatusCode != 401 {
		t.Errorf("the API, not signed in: %d", res.StatusCode)
	}
	if res := h.as("editor", "GET", "/membership/admin/", nil); res.StatusCode != 403 {
		t.Errorf("an editor without the claim: %d", res.StatusCode)
	}
	if res := h.as("editor", "GET", "/membership/admin/api/members", nil); res.StatusCode != 403 {
		t.Errorf("the API, without the claim: %d", res.StatusCode)
	}
	// A member of the site, signed in to the members' signet, is nobody
	// here.
	h.member("m", "m@example.com", "basic")
	if res := h.req("GET", "/membership/admin/api/members", "m", nil, nil); res.StatusCode != 401 {
		t.Errorf("a member: %d", res.StatusCode)
	}
	for _, who := range []string{"boss", "listed"} {
		res := h.as(who, "GET", "/membership/admin/", nil)
		body := readAll(res)
		if res.StatusCode != 200 || !strings.Contains(body, `<script src="admin.js" defer>`) ||
			!strings.Contains(res.Header.Get("Content-Security-Policy"), "script-src 'self'") {
			t.Errorf("%s: %d %v", who, res.StatusCode, res.Header)
		}
	}
	if res := h.as("boss", "GET", "/membership/admin/admin.js", nil); res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/javascript") {
		t.Errorf("admin.js: %d %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
	if res := h.as("boss", "GET", "/membership/admin", nil); res.StatusCode != 301 {
		t.Errorf("without the slash: %d", res.StatusCode)
	}
}

func adminList(t *testing.T, h *harness) map[string]any {
	t.Helper()
	res := h.as("boss", "GET", "/membership/admin/api/members", nil)
	if res.StatusCode != 200 {
		t.Fatalf("list: %d %s", res.StatusCode, readAll(res))
	}
	var out map[string]any
	json.NewDecoder(res.Body).Decode(&out)
	return out
}

func TestAdminChanges(t *testing.T) {
	h := newHarness(t)
	withAdmins(t, h)
	h.member("a", "ann@example.com", "basic")
	post := func(what string, body map[string]any) (int, string) {
		res := h.as("boss", "POST", "/membership/admin/api/"+what, body)
		return res.StatusCode, readAll(res)
	}

	list := adminList(t, h)
	ms := list["members"].([]any)
	ann := ms[0].(map[string]any)
	if list["site"] != "T" || list["admin"] != "boss@editors.test" || len(ms) != 1 || ann["email"] != "ann@example.com" ||
		ann["license"] != "accepted" || ann["state"] != "active" || len(list["levels"].([]any)) != 2 {
		t.Errorf("list = %v", list)
	}

	// Add a member: the address as the account has it, a name, a level.
	for _, c := range []struct {
		body map[string]any
		code int
	}{
		{map[string]any{"email": "Bob <bob@example.com>", "name": "Bob", "level": "basic"}, 400},
		{map[string]any{"email": "bob", "name": "Bob", "level": "basic"}, 400},
		{map[string]any{"email": "bob@example.com", "name": "", "level": "basic"}, 400},
		{map[string]any{"email": "bob@example.com", "name": "Bob", "level": "gold"}, 400},
		{map[string]any{"email": "Bob@Example.com", "name": "Bob", "level": "vip"}, 200},
		{map[string]any{"email": "bob@example.com", "name": "Bob", "level": "vip"}, 409},
	} {
		if code, body := post("add", c.body); code != c.code {
			t.Errorf("add %v: %d %s, want %d", c.body, code, body, c.code)
		}
	}
	bob, _ := h.svc.Store.Get(context.Background(), "bob@example.com")
	if bob.Level != "vip" || bob.State != StateActive || bob.MailPosts || bob.LicenseAnswer != "" {
		t.Errorf("bob = %+v", bob)
	}

	// A level.
	if code, _ := post("level", map[string]any{"email": "ann@example.com", "level": "gold"}); code != 400 {
		t.Errorf("a level that is not: %d", code)
	}
	if code, _ := post("level", map[string]any{"email": "nobody@example.com", "level": "vip"}); code != 404 {
		t.Errorf("no such member: %d", code)
	}
	if code, body := post("level", map[string]any{"email": "ann@example.com", "level": "vip"}); code != 200 {
		t.Errorf("level: %d %s", code, body)
	}
	if got := h.check("a", "/members/gold.html"); got != 200 {
		t.Errorf("made vip, ann opens gold: %d", got)
	}

	// Asked to be deleted: locked, or restored.
	h.req("POST", "/membership/api/delete", "a", map[string]any{"confirm": true}, nil)
	if code, _ := post("restore", map[string]any{"email": "bob@example.com"}); code != 404 {
		t.Errorf("restoring an active member: %d", code)
	}
	if code, _ := post("restore", map[string]any{"email": "ann@example.com"}); code != 200 {
		t.Errorf("restore: %d", code)
	}
	if got := h.check("a", "/members/club.html"); got != 200 {
		t.Errorf("restored, ann opens club: %d", got)
	}
	h.req("POST", "/membership/api/delete", "a", map[string]any{"confirm": true}, nil)
	if code, _ := post("locked", map[string]any{"email": "ann@example.com"}); code != 200 {
		t.Errorf("locked: %d", code)
	}
	if m, _ := h.svc.Store.Get(context.Background(), "ann@example.com"); m.State != StateDeleted {
		t.Errorf("ann = %+v", m)
	}
	if code, _ := post("locked", map[string]any{"email": "bob@example.com"}); code != 404 {
		t.Errorf("locking an active member: %d", code)
	}
	if got := h.check("a", "/members/club.html"); got != 403 {
		t.Errorf("deleted, ann opens club: %d", got)
	}

	// Remove: asked for in so many words.
	if code, _ := post("remove", map[string]any{"email": "bob@example.com"}); code != 400 {
		t.Errorf("remove without confirm: %d", code)
	}
	if code, _ := post("remove", map[string]any{"email": "bob@example.com", "confirm": true}); code != 200 {
		t.Errorf("remove: %d", code)
	}
	if _, err := h.svc.Store.Get(context.Background(), "bob@example.com"); err != ErrNoMember {
		t.Errorf("bob is still there: %v", err)
	}
	if code, _ := post("frobnicate", map[string]any{"email": "x@example.com"}); code != 404 {
		t.Errorf("an unknown change: %d", code)
	}

	// A change from another site, or not as JSON, or by an editor
	// without the claim, is refused.
	res := h.req("POST", "/membership/admin/api/level", "", map[string]any{"email": "ann@example.com", "level": "basic"},
		map[string]string{"Cookie": "signetid=boss", "Origin": "https://evil.test"})
	if res.StatusCode != 403 {
		t.Errorf("from another site: %d", res.StatusCode)
	}
	if res := h.as("editor", "POST", "/membership/admin/api/add", map[string]any{"email": "e@example.com", "name": "E", "level": "basic"}); res.StatusCode != 403 {
		t.Errorf("an editor without the claim: %d", res.StatusCode)
	}
}

// The license column: accepted, an earlier version, declined, none.
func TestAdminLicenseState(t *testing.T) {
	h := newHarness(t)
	withAdmins(t, h)
	h.member("a", "ann@example.com", "basic")
	h.svc.Store.Create(context.Background(), Member{Email: "old@example.com", Name: "Old", Level: "basic",
		LicenseVersion: "2020-01-01T00:00:00Z", LicenseAnswer: LicenseAccepted}, time.Now())
	h.svc.Store.Create(context.Background(), Member{Email: "new@example.com", Name: "New", Level: "basic"}, time.Now())
	got := map[string]string{}
	for _, m := range adminList(t, h)["members"].([]any) {
		mm := m.(map[string]any)
		got[mm["email"].(string)] = mm["license"].(string)
	}
	if got["ann@example.com"] != "accepted" || got["old@example.com"] != "old" || got["new@example.com"] != "" {
		t.Errorf("licenses: %v", got)
	}
}

func TestAdminConfig(t *testing.T) {
	base := Config{Listen: "127.0.0.1:1", Content: "/c", Database: "/d",
		Signet: Signet{ValidateURL: "http://m/v", APIKeyFile: "/k", Cookie: "snfmember"}}
	ok := Admin{Signet: Signet{ValidateURL: "http://e/v", APIKeyFile: "/ak", Cookie: "signetid"}, Login: "/auth/login"}
	for name, c := range map[string]struct {
		edit func(*Admin)
		want string
	}{
		"good":            {func(*Admin) {}, ""},
		"no url":          {func(a *Admin) { a.ValidateURL = "" }, "admin.validate_url is required"},
		"no key":          {func(a *Admin) { a.APIKeyFile = "" }, "admin.api_key_file"},
		"same cookie":     {func(a *Admin) { a.Cookie = "snfmember" }, "the same"},
		"members' signet": {func(a *Admin) { a.ValidateURL = "http://m/v" }, "the members' signet"},
		"no login":        {func(a *Admin) { a.Login = "" }, "admin.login"},
		"login elsewhere": {func(a *Admin) { a.Login = "//evil.test/login" }, "admin.login"},
		"apps bar":        {func(a *Admin) { a.AppsBar = "/editor/apps/bar.js" }, ""},
		"bar elsewhere":   {func(a *Admin) { a.AppsBar = "//evil.test/apps/bar.js" }, "admin.apps_bar"},
		"bar not the bar": {func(a *Admin) { a.AppsBar = "/editor/evil.js" }, "admin.apps_bar"},
		"bar quoted":      {func(a *Admin) { a.AppsBar = `/x"><script>/apps/bar.js` }, "admin.apps_bar"},
	} {
		cfg := base
		a := ok
		c.edit(&a)
		cfg.Admin = &a
		err := cfg.validate()
		if (err == nil) != (c.want == "") || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// The panel's mail: each member's address state, the latest messages
// and bounces, and the administrator's word that an address works
// again (which also takes it off the provider's lists).
func TestAdminMail(t *testing.T) {
	h, site := mailSite(t)
	withAdmins(t, h)
	f := newFakeMailgun(t)
	cfg := f.config(t)
	prov, err := NewProvider(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h.svc.Mail, h.svc.Provider = cfg, prov
	ctx := context.Background()
	MailPublished(ctx, h.svc.Store, h.content, site, cfg, prov, GraceOf(nil), "gold:1",
		Published{Slug: "gold", Title: "Gold", Reach: []string{"vip"}}, time.Now())
	if _, err := h.svc.Store.Bounce(ctx, "vip@example.com", BounceHard, "mailgun", "550 no such user", "e1", 0, time.Now()); err != nil {
		t.Fatal(err)
	}

	var list struct {
		Members []map[string]any `json:"members"`
	}
	json.NewDecoder(h.as("boss", "GET", "/membership/admin/api/members", nil).Body).Decode(&list)
	for _, m := range list.Members {
		want := "ok"
		if m["email"] == "vip@example.com" {
			want = "bounced"
		}
		if m["mail_state"] != want {
			t.Errorf("%s: mail_state %v, want %s", m["email"], m["mail_state"], want)
		}
	}

	res := h.as("boss", "GET", "/membership/admin/api/mail", nil)
	var mail struct {
		Provider string           `json:"provider"`
		Messages []map[string]any `json:"messages"`
		Bounces  []map[string]any `json:"bounces"`
	}
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&mail) != nil {
		t.Fatalf("api/mail: %d", res.StatusCode)
	}
	if mail.Provider != "mailgun" || len(mail.Messages) != 2 || mail.Messages[0]["title"] != "Gold" ||
		len(mail.Bounces) != 1 || mail.Bounces[0]["detail"] != "550 no such user" || mail.Bounces[0]["kind"] != "hard" {
		t.Errorf("api/mail: %+v", mail)
	}
	if res := h.as("editor", "GET", "/membership/admin/api/mail", nil); res.StatusCode != 403 {
		t.Errorf("api/mail without the claim: %d", res.StatusCode)
	}

	// It works again, says the administrator.
	if res := h.as("boss", "POST", "/membership/admin/api/mail-ok", map[string]any{"email": "vip@example.com"}); res.StatusCode != 200 {
		t.Fatalf("mail-ok: %d %s", res.StatusCode, readAll(res))
	}
	if m, _ := h.svc.Store.Get(ctx, "vip@example.com"); m.MailState != MailOK || m.MailStateAt.IsZero() {
		t.Errorf("after mail-ok: %s %v", m.MailState, m.MailStateAt)
	}
	if got := strings.Join(f.deleted, " "); !strings.Contains(got, "bounces/vip@example.com") {
		t.Errorf("Mailgun's lists: %q", got)
	}
	if res := h.as("boss", "POST", "/membership/admin/api/mail-ok", map[string]any{"email": "nobody@example.com"}); res.StatusCode != 404 {
		t.Errorf("mail-ok for nobody: %d", res.StatusCode)
	}
}

// The member's own page is told its address's state.
func TestMeMailState(t *testing.T) {
	h, _ := mailSite(t)
	ctx := context.Background()
	h.sessions["v"] = "vip@example.com"
	if m := h.me("v")["member"].(map[string]any); m["mail_state"] != "ok" || m["mail_state_at"] != nil {
		t.Errorf("ok: %v", m)
	}
	h.svc.Store.Bounce(ctx, "vip@example.com", BounceComplaint, "mailgun", "", "c1", 0, time.Now())
	if m := h.me("v")["member"].(map[string]any); m["mail_state"] != "complained" || m["mail_state_at"] == nil {
		t.Errorf("complained: %v", m)
	}
}

// Soft bounces before the address was said to work again do not count
// towards the next three.
func TestSoftBouncesAfterClear(t *testing.T) {
	h, _ := mailSite(t)
	s := h.svc.Store
	ctx := context.Background()
	t0 := time.Now().Add(-time.Hour)
	s.Bounce(ctx, "vip@example.com", BounceSoft, "local", "", "s1", 0, t0)
	s.Bounce(ctx, "vip@example.com", BounceSoft, "local", "", "s2", 0, t0.Add(time.Minute))
	if err := s.ClearMailState(ctx, "vip@example.com", t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Bounce(ctx, "vip@example.com", BounceSoft, "local", "", "s3", 0, t0.Add(3*time.Minute)); st != MailOK {
		t.Errorf("one soft bounce after the clear: %s", st)
	}
	s.Bounce(ctx, "vip@example.com", BounceSoft, "local", "", "s4", 0, t0.Add(4*time.Minute))
	if st, _ := s.Bounce(ctx, "vip@example.com", BounceSoft, "local", "", "s5", 0, t0.Add(5*time.Minute)); st != MailBounced {
		t.Errorf("three soft bounces after the clear: %s", st)
	}
}

// With admin.apps_bar, the panel's page loads the editor's apps bar;
// without, it does not.
func TestAdminAppsBar(t *testing.T) {
	h := newHarness(t)
	withAdmins(t, h)
	page := func() string {
		res := h.as("boss", "GET", "/membership/admin/", nil)
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != 200 {
			t.Fatalf("the panel: %d", res.StatusCode)
		}
		return string(b)
	}
	if strings.Contains(page(), "apps/bar.js") {
		t.Error("a bar nobody asked for")
	}
	h.svc.AppsBar = "/editor/apps/bar.js"
	if p := page(); !strings.Contains(p, `<script src="/editor/apps/bar.js" defer></script>`+"\n</head>") {
		t.Errorf("no bar:\n%s", p)
	}
}
