// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/obtusenet/populi/internal/content"
	"github.com/obtusenet/populi/internal/signet"
)

// Service answers the web server and the site's pages
// (populi(8)).  Under the membership section's service path:
//
//	GET  <service>/check           may this session open X-Forwarded-Uri?
//	GET  <service>/api/me          who is signed in, and as what member
//	POST <service>/api/signup      become a member
//	POST <service>/api/license     answer the license
//	POST <service>/api/mail        mail on publish, on or off
//	POST <service>/api/delete      ask for the account to be deleted
//	GET  <service>/unsubscribe     the unsubscribe page of a mail's link
//	POST <service>/unsubscribe     unsubscribe (the page's button, or
//	                               a mail program's one click)
//
// and, for a web server that cannot ask (OpenBSD httpd), the files of
// the members' directory, each checked as <service>/check would.
type Service struct {
	Content string // the content repository
	Out     string // the built site; empty: site.yaml's output_dir
	Store   *Store
	Signet  *signet.Validator
	// Admins is the editors' signet, for the administration panel; nil:
	// no panel.  AdminLogin is its sign-in page.
	Admins     *signet.Validator
	AdminLogin string
	// AppsBar is the editor's apps bar script the panel's page loads
	// (populi.yaml admin.apps_bar); "": none.
	AppsBar string
	Log     *log.Logger
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Mail and Provider send the mail queue (RunMail); a nil Provider
	// sends nothing.
	Mail     Mail
	Provider Provider
	// Payment is how members pay (populi.yaml payment); nil: populi
	// takes no payments.  StripeKey is the stripe provider's key, read
	// when the service starts.
	Payment   *Payment
	StripeKey StripeKey
	// PayProvider takes the payments; nil: none (pay.go).
	PayProvider PayProvider

	mu      sync.Mutex
	site    Site
	siteErr error
	siteAt  string // the settings files' times and sizes when read

	// The paid levels' prices, kept a while (pay.go).
	priceCache  map[string]Price
	priceLevels string
	priceAt     time.Time

	// The build's access file, read again when it changes.
	access     map[string][]string
	accessPath string
	accessAt   time.Time
	accessSize int64
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log.Printf(format, args...)
	}
}

// loadSite answers the site's membership, read again when site.yaml or
// one of the add-on's files has changed (settingsFiles).
func (s *Service) loadSite() (Site, error) {
	var stamp string
	for _, f := range settingsFiles(s.Content) {
		if st, err := os.Stat(f); err == nil {
			stamp += st.ModTime().String() + fmt.Sprint(st.Size()) + ";"
		} else {
			stamp += "-;"
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if stamp != s.siteAt {
		s.site, s.siteErr = LoadSite(s.Content)
		s.siteAt = stamp
	}
	return s.site, s.siteErr
}

func (s *Service) outDir(site Site) string {
	if s.Out != "" {
		return s.Out
	}
	return site.OutputPath(s.Content)
}

// ServeHTTP routes a request.
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	site, err := s.loadSite()
	if err != nil {
		s.logf("populi: site.yaml: %v", err)
		http.Error(w, "the site's configuration does not load", http.StatusServiceUnavailable)
		return
	}
	if !site.MembershipOn() {
		// Nothing of the levels is built, and nobody is a member.
		http.Error(w, "membership is off", http.StatusServiceUnavailable)
		return
	}
	svc := strings.TrimRight(site.Membership.Service, "/")
	p := r.URL.Path
	if rest, ok := strings.CutPrefix(p, svc+"/"); ok {
		s.serviceRoute(w, r, site, rest)
		return
	}
	dir := "/" + site.Membership.Dir
	if p == dir || p == dir+"/" {
		// The members' directory has no front page: the site's is the
		// list of its pages, members' and not.
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	if strings.HasPrefix(p, dir+"/") {
		s.serveMembersFile(w, r, site, p)
		return
	}
	http.NotFound(w, r)
}

func (s *Service) serviceRoute(w http.ResponseWriter, r *http.Request, site Site, rest string) {
	if rest == "admin" {
		http.Redirect(w, r, strings.TrimRight(site.Membership.Service, "/")+"/admin/", http.StatusMovedPermanently)
		return
	}
	if a, ok := strings.CutPrefix(rest, "admin/"); ok {
		s.adminRoute(w, r, site, a)
		return
	}
	switch {
	case rest == "check" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		s.handleCheck(w, r, site)
	case rest == "unsubscribe" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		s.handleUnsubscribePage(w, r)
	case rest == "unsubscribe" && r.Method == http.MethodPost:
		s.handleUnsubscribe(w, r)
	case rest == "api/me" && r.Method == http.MethodGet:
		s.handleMe(w, r, site)
	case rest == "api/levels" && r.Method == http.MethodGet:
		s.handleLevels(w, site)
	case rest == "api/prices" && r.Method == http.MethodGet:
		s.handlePrices(w, r, site)
	case rest == "members.js" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		serveScript(w, r)
	case strings.HasPrefix(rest, "api/") && r.Method == http.MethodPost:
		if msg := sameSiteJSON(r); msg != "" {
			writeErr(w, http.StatusForbidden, msg)
			return
		}
		switch rest {
		case "api/signup":
			s.handleSignup(w, r, site)
		case "api/license":
			s.handleLicense(w, r, site)
		case "api/mail":
			s.handleMail(w, r)
		case "api/delete":
			s.handleDelete(w, r)
		case "api/pay":
			s.handlePay(w, r, site)
		case "api/pay/done":
			s.handlePayDone(w, r, site)
		case "api/pay/portal":
			s.handlePortal(w, r, site)
		case "api/describe/access", "api/describe/tags":
			s.handleDescribe(w, r, site, strings.TrimPrefix(rest, "api/describe/"))
		default:
			writeErr(w, http.StatusNotFound, "no such endpoint")
		}
	case strings.HasPrefix(rest, "api/"):
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	default:
		http.NotFound(w, r)
	}
}

// --- deciding access --------------------------------------------------------

// The build's access file (populi(8)): each members page's
// levels, in the members' directory.
const accessFile = ".access.json"

// pageOfPath answers the members page a path of the members' directory
// belongs to: /<dir>/<slug>.html, or one of its files,
// /<dir>/assets/<slug>/<file>.  false for a path outside the members'
// directory, or one that is no page's.
func pageOfPath(site Site, p string) (string, bool) {
	rest, ok := strings.CutPrefix(p, "/"+site.Membership.Dir+"/")
	if !ok {
		return "", false
	}
	if slug, ok := strings.CutSuffix(rest, ".html"); ok && content.ValidSlug(slug) {
		return slug, true
	}
	if a, ok := strings.CutPrefix(rest, "assets/"); ok {
		slug, file, ok := strings.Cut(a, "/")
		if ok && content.ValidSlug(slug) && file != "" {
			return slug, true
		}
	}
	return "", false
}

// pageLevels answers the levels of a members page from the build's
// access file, read again when it changes; false for a page that is not
// in it.  An error is a site that cannot be read.
func (s *Service) pageLevels(site Site, slug string) ([]string, bool, error) {
	p := filepath.Join(s.outDir(site), site.Membership.Dir, accessFile)
	st, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		// No page for members is built (yet): none opens.
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p != s.accessPath || !st.ModTime().Equal(s.accessAt) || st.Size() != s.accessSize {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, false, err
		}
		var m map[string][]string
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, false, fmt.Errorf("%s: %w", p, err)
		}
		s.access, s.accessPath, s.accessAt, s.accessSize = m, p, st.ModTime(), st.Size()
	}
	levels, ok := s.access[slug]
	return levels, ok, nil
}

// verdict is what a session may do with a members page.
type verdict int

const (
	allowed    verdict = iota // the member's level reaches it
	notSigned                 // no session: sign in
	notAllowed                // signed in, but not a member whose level reaches it
	noPage                    // no members page: nothing to open
	broken                    // signet or the database cannot answer: nothing opens
)

// decide answers whether the request's session may open the members
// page slug: a member, active, who has accepted the current license
// when the site has one, and whose level is one of the page's levels or
// includes one of them.
func (s *Service) decide(r *http.Request, site Site, slug string) verdict {
	levels, ok, err := s.pageLevels(site, slug)
	switch {
	case err != nil:
		s.logf("populi: the access file: %v", err)
		return broken
	case !ok:
		return noPage
	}
	sess, err := s.Signet.Validate(r)
	switch {
	case errors.Is(err, signet.ErrNoCookie), errors.Is(err, signet.ErrInvalid):
		return notSigned
	case err != nil:
		s.logf("populi: signet: %v", err)
		return broken
	}
	m, err := s.Store.Get(r.Context(), sess.User)
	switch {
	case errors.Is(err, ErrNoMember):
		return notAllowed
	case err != nil:
		s.logf("populi: database: %v", err)
		return broken
	}
	_ = s.Store.Seen(r.Context(), m.Email, s.now())
	if m.State != StateActive {
		return notAllowed
	}
	if site.Membership.License != "" {
		version, err := s.licenseVersion(site)
		if err != nil {
			s.logf("populi: the license page: %v", err)
			return broken
		}
		if m.LicenseAnswer != LicenseAccepted || m.LicenseVersion != version {
			return notAllowed
		}
	}
	// The member's level, as it is now (an administrator's grant, a
	// current subscription, their own unpaid level, the free level),
	// reaches the page when it is one of the page's levels or includes
	// one of them.
	level := site.LevelOf(m, s.now(), GraceOf(s.Payment))
	if level == "" {
		return notAllowed
	}
	for _, l := range site.Reach(levels) {
		if l.Name == level {
			return allowed
		}
	}
	return notAllowed
}

// handleCheck answers a web server's forward-auth: 200, 401 or 403, for
// the path in X-Forwarded-Uri, which the web server sets (the visitor's
// own query never chooses it).  A path of the members' directory that is
// no members page's is 200 when the site has no such file, so the web
// server answers its own 404, and 403 when it has one, or for a path
// that is not one the builder writes (the access file): nginx's
// auth_request takes no other answer.  A path outside the members'
// directory is a mistake in the web server's configuration: 400, and
// nothing opens.
func (s *Service) handleCheck(w http.ResponseWriter, r *http.Request, site Site) {
	w.Header().Set("Cache-Control", "no-store")
	u, err := url.ParseRequestURI(r.Header.Get("X-Forwarded-Uri"))
	if err != nil {
		http.Error(w, "check: no X-Forwarded-Uri from the web server", http.StatusBadRequest)
		return
	}
	if !strings.HasPrefix(u.Path, "/"+site.Membership.Dir+"/") {
		http.Error(w, "check: "+u.Path+" is not in the members' directory", http.StatusBadRequest)
		return
	}
	file, ok := cleanPath(u.Path)
	if !ok {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	v := noPage
	if slug, ok := pageOfPath(site, file); ok {
		v = s.decide(r, site, slug)
	}
	switch v {
	case allowed:
		w.WriteHeader(http.StatusOK)
	case notSigned:
		w.WriteHeader(http.StatusUnauthorized)
	case notAllowed:
		w.WriteHeader(http.StatusForbidden)
	case noPage:
		if s.siteHas(site, file) {
			w.WriteHeader(http.StatusForbidden)
		} else {
			w.WriteHeader(http.StatusOK)
		}
	default:
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}

// siteHas reports whether the built site has a file at the path; true
// when it cannot tell, so that nothing opens.
func (s *Service) siteHas(site Site, file string) bool {
	root, err := os.OpenRoot(s.outDir(site))
	if err != nil {
		return true
	}
	defer root.Close()
	_, err = root.Stat(strings.TrimPrefix(file, "/"))
	return !errors.Is(err, fs.ErrNotExist)
}

// --- the members' files, for a web server that cannot ask ----------------

var types = map[string]string{
	".html": "text/html; charset=utf-8", ".css": "text/css; charset=utf-8",
	".js": "text/javascript; charset=utf-8", ".json": "application/json",
	".xml": "application/xml", ".png": "image/png", ".jpg": "image/jpeg",
	".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
	".avif": "image/avif", ".svg": "image/svg+xml", ".pdf": "application/pdf",
	".woff2": "font/woff2", ".mp4": "video/mp4", ".webm": "video/webm",
	".mp3": "audio/mpeg", ".txt": "text/plain; charset=utf-8",
}

// cleanPath is a request path the file mode serves: letters, digits,
// ".", "_", "-" and "/", with no component that is empty, "..", or
// starts with a dot.  "/" at the end is index.html.
func cleanPath(p string) (string, bool) {
	for _, c := range p {
		if !(c == '/' || c == '.' || c == '_' || c == '-' || c < 128 && (unicode.IsLetter(c) || unicode.IsDigit(c))) {
			return "", false
		}
	}
	if strings.HasSuffix(p, "/") {
		p += "index.html"
	}
	for _, part := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return "", false
		}
	}
	return p, true
}

// serveMembersFile serves a file of the members' directory to a member
// whose level reaches its page.  Without a session the reader is sent to
// the sign-in page; without the level, to the subscribe page; each with
// the page they asked for as referrer.  A path that is no members
// page's, or names a file starting with a dot (the access file), is
// 404.
func (s *Service) serveMembersFile(w http.ResponseWriter, r *http.Request, site Site, p string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	file, ok := cleanPath(p)
	if !ok {
		http.NotFound(w, r)
		return
	}
	slug, ok := pageOfPath(site, file)
	if !ok {
		http.NotFound(w, r)
		return
	}
	switch s.decide(r, site, slug) {
	case noPage:
		http.NotFound(w, r)
		return
	case notSigned:
		http.Redirect(w, r, "/"+site.Membership.Signin+".html?referrer="+url.QueryEscape(p), http.StatusFound)
		return
	case notAllowed:
		http.Redirect(w, r, "/"+site.Membership.Subscribe+".html?referrer="+url.QueryEscape(p), http.StatusFound)
		return
	case broken:
		h.Set("Retry-After", "30")
		http.Error(w, "the member service cannot answer now", http.StatusServiceUnavailable)
		return
	}
	root, err := os.OpenRoot(s.outDir(site))
	if err != nil {
		s.logf("populi: the site: %v", err)
		http.Error(w, "the site cannot be read", http.StatusServiceUnavailable)
		return
	}
	defer root.Close()
	f, err := root.Open(strings.TrimPrefix(file, "/"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	ext := strings.ToLower(path.Ext(file))
	ct, ok := types[ext]
	if !ok {
		if ct = mime.TypeByExtension(ext); ct == "" {
			ct = "application/octet-stream"
		}
	}
	h.Set("Content-Type", ct)
	// A members page may be kept by the reader's browser a short while,
	// never by a cache between: Vary on the cookie.
	h.Set("Cache-Control", "private, max-age=300")
	h.Set("Vary", "Cookie")
	if ext == ".svg" {
		h.Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'; frame-ancestors 'none'")
	}
	http.ServeContent(w, r, "", st.ModTime(), f)
}

// --- the member API --------------------------------------------------------

// sameSiteJSON refuses a change from another site, or one not sent as
// JSON (which a form on another site cannot send without asking).
func sameSiteJSON(r *http.Request) string {
	if ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); ct != "application/json" {
		return "send the body as application/json"
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return "a change from another site is refused"
	}
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		if err != nil || u.Host != r.Host {
			return "a change from another site is refused"
		}
	}
	return ""
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// readJSON reads a small JSON body into v.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "the body is not what this endpoint takes: "+err.Error())
		return false
	}
	return true
}

// session answers the signed-in account, or writes why there is none.
func (s *Service) session(w http.ResponseWriter, r *http.Request) (string, bool) {
	sess, err := s.Signet.Validate(r)
	switch {
	case errors.Is(err, signet.ErrNoCookie), errors.Is(err, signet.ErrInvalid):
		writeErr(w, http.StatusUnauthorized, "not signed in")
		return "", false
	case err != nil:
		s.logf("populi: signet: %v", err)
		writeErr(w, http.StatusServiceUnavailable, "signet cannot answer now")
		return "", false
	}
	return NormalizeEmail(sess.User), true
}

// licenseVersion is the version of the site's license (LicenseVersion).
func (s *Service) licenseVersion(site Site) (string, error) {
	return LicenseVersion(s.Content, site)
}

// LicenseVersion is the version of the site's license: its page's
// updated time, which the editor sets on every save, or its date, or
// failing both its content's hash.  A member accepts each version.
func LicenseVersion(contentDir string, site Site) (string, error) {
	slug := site.Membership.License
	raw, err := os.ReadFile(filepath.Join(contentDir, "pages", slug+".md"))
	if err != nil {
		return "", err
	}
	fm, err := content.ParsePage(raw)
	if err != nil {
		return "", err
	}
	switch {
	case !fm.Updated.IsZero():
		return fm.Updated.UTC().Format(time.RFC3339), nil
	case !fm.Date.IsZero():
		return fm.Date.UTC().Format(time.RFC3339), nil
	}
	// scribe's etag of the file: the first 12 hex digits of its SHA-256.
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:6]), nil
}

type levelOut struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Paid  bool   `json:"paid"`
}

type licenseOut struct {
	URL     string `json:"url"`
	Version string `json:"version"`
}

type memberOut struct {
	Name string `json:"name"`
	// Level is the level the member reads as now; Chosen the one they
	// chose (or were given) themselves; both "" for none.
	Level  string `json:"level"`
	Chosen string `json:"chosen"`
	// Payment is what the provider said of their subscription, for a
	// member who has paid or started to; Granted says an administrator
	// gave them their level.
	Payment   *paymentOut `json:"payment,omitempty"`
	Granted   bool        `json:"granted,omitempty"`
	State     string      `json:"state"`
	Since     string      `json:"since"`
	MailPosts bool        `json:"mail"`
	// License is whether the member has accepted the current license;
	// true on a site without one.
	License bool `json:"license"`
	// LicenseDeclined is whether their last answer was no.
	LicenseDeclined bool `json:"license_declined,omitempty"`
	// MailState is what the mail system says of the address: ok,
	// bounced or complained (populi(8), BOUNCES); MailStateAt
	// is when it bounced or complained.
	MailState   string `json:"mail_state"`
	MailStateAt string `json:"mail_state_at,omitempty"`
}

type paymentOut struct {
	Provider    string `json:"provider"`
	Status      string `json:"status"`
	Level       string `json:"level"`
	PaidThrough string `json:"paid_through,omitempty"`
	Ends        string `json:"ends,omitempty"`
}

func paymentOf(b Billing) *paymentOut {
	if b.Customer == "" {
		return nil
	}
	p := &paymentOut{Provider: b.Provider, Status: b.Status, Level: b.Level}
	if !b.PaidThrough.IsZero() {
		p.PaidThrough = stamp(b.PaidThrough)
	}
	if !b.Ends.IsZero() {
		p.Ends = stamp(b.Ends)
	}
	return p
}

type addonOut struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Settings string `json:"settings"`
}

type meOut struct {
	SignedIn bool        `json:"signed_in"`
	Email    string      `json:"email,omitempty"`
	Member   *memberOut  `json:"member"`
	Levels   []levelOut  `json:"levels"`
	License  *licenseOut `json:"license"`
	// Payments is the payment provider's name, or "" for a site that
	// takes no payments: whether the pages offer to pay.
	Payments string `json:"payments"`
	// Addons are the add-ons whose settings the manage page shows, for
	// an active member; empty otherwise.
	Addons []addonOut `json:"addons"`
}

// handleMe answers who is signed in and as what member, and what the
// pages need to offer: the levels and the license.  Without a session
// it is still 200, with signed_in false, so a page can offer to sign in.
func (s *Service) handleMe(w http.ResponseWriter, r *http.Request, site Site) {
	out := meOut{Levels: []levelOut{}, Addons: []addonOut{}}
	if s.PayProvider != nil {
		out.Payments = s.PayProvider.Name()
	}
	for _, l := range site.Access {
		out.Levels = append(out.Levels, levelOut{l.Name, l.Label, l.Paid})
	}
	version := ""
	if slug := site.Membership.License; slug != "" {
		v, err := s.licenseVersion(site)
		if err != nil {
			s.logf("populi: the license page: %v", err)
			writeErr(w, http.StatusServiceUnavailable, "the license page cannot be read")
			return
		}
		version = v
		out.License = &licenseOut{URL: "/" + slug + ".html", Version: v}
	}
	sess, err := s.Signet.Validate(r)
	switch {
	case errors.Is(err, signet.ErrNoCookie), errors.Is(err, signet.ErrInvalid):
		writeJSON(w, http.StatusOK, out)
		return
	case err != nil:
		s.logf("populi: signet: %v", err)
		writeErr(w, http.StatusServiceUnavailable, "signet cannot answer now")
		return
	}
	out.SignedIn = true
	out.Email = NormalizeEmail(sess.User)
	m, err := s.Store.Get(r.Context(), out.Email)
	switch {
	case errors.Is(err, ErrNoMember):
	case err != nil:
		s.logf("populi: database: %v", err)
		writeErr(w, http.StatusServiceUnavailable, "the member database cannot answer now")
		return
	default:
		_ = s.Store.Seen(r.Context(), m.Email, s.now())
		out.Member = &memberOut{
			Name: m.Name, Level: site.LevelOf(m, s.now(), GraceOf(s.Payment)), Chosen: m.Level,
			Payment: paymentOf(m.Billing), Granted: m.Grant.Level != "",
			State: m.State, Since: stamp(m.CreatedAt), MailPosts: m.MailPosts,
			License:         out.License == nil || (m.LicenseAnswer == LicenseAccepted && m.LicenseVersion == version),
			LicenseDeclined: m.LicenseAnswer == LicenseDeclined,
			MailState:       m.MailState,
		}
		if m.MailState != MailOK && !m.MailStateAt.IsZero() {
			out.Member.MailStateAt = stamp(m.MailStateAt)
		}
		if m.State == StateActive {
			for _, a := range site.Membership.Addons {
				out.Addons = append(out.Addons, addonOut{a.Name, a.Label, a.Settings})
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// checkName is the name a member gives, or why it will not do.
func checkName(n string) (string, string) {
	n = strings.TrimSpace(n)
	switch {
	case n == "":
		return "", "give your name"
	case utf8.RuneCountInString(n) > 100:
		return "", "a name of 100 characters at most"
	case strings.IndexFunc(n, unicode.IsControl) >= 0:
		return "", "a name on one line, without control characters"
	}
	return n, ""
}

// handleSignup makes the signed-in account a member: a name, a level,
// and on a site with a license, its current version accepted.  A paid
// level chosen is not theirs until they pay for it (pay: true says so);
// until then they read as the free level.
func (s *Service) handleSignup(w http.ResponseWriter, r *http.Request, site Site) {
	email, ok := s.session(w, r)
	if !ok {
		return
	}
	var in struct {
		Name    string `json:"name"`
		Level   string `json:"level"`
		License string `json:"license"`
		Mail    bool   `json:"mail"`
	}
	if !readJSON(w, r, &in) {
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
	m := Member{Email: email, Name: name, Level: in.Level, MailPosts: in.Mail}
	if site.Membership.License != "" {
		version, err := s.licenseVersion(site)
		if err != nil {
			s.logf("populi: the license page: %v", err)
			writeErr(w, http.StatusServiceUnavailable, "the license page cannot be read")
			return
		}
		if in.License != version {
			writeErr(w, http.StatusConflict, "accept the license, as it is now, to become a member")
			return
		}
		m.LicenseVersion, m.LicenseAnswer = version, LicenseAccepted
	}
	created, err := s.Store.Create(r.Context(), m, s.now())
	switch {
	case errors.Is(err, ErrExists):
		writeErr(w, http.StatusConflict, "this account is a member already")
		return
	case err != nil:
		s.logf("populi: signup %s: %v", email, err)
		writeErr(w, http.StatusInternalServerError, "the member could not be written")
		return
	}
	s.logf("populi: %s is a member, level %s", created.Email, created.Level)
	l, _ := site.Level(created.Level)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "level": site.LevelOf(created, s.now(), GraceOf(s.Payment)),
		"pay": l.Paid && s.PayProvider != nil})
}

// handleLicense records the member's answer to the current license.
func (s *Service) handleLicense(w http.ResponseWriter, r *http.Request, site Site) {
	email, ok := s.session(w, r)
	if !ok {
		return
	}
	var in struct {
		Version string `json:"version"`
		Accept  *bool  `json:"accept"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Accept == nil {
		writeErr(w, http.StatusBadRequest, "accept is true or false")
		return
	}
	if site.Membership.License == "" {
		writeErr(w, http.StatusNotFound, "this site has no license")
		return
	}
	version, err := s.licenseVersion(site)
	if err != nil {
		s.logf("populi: the license page: %v", err)
		writeErr(w, http.StatusServiceUnavailable, "the license page cannot be read")
		return
	}
	if in.Version != version {
		writeErr(w, http.StatusConflict, "the license has changed since the page was loaded: read it again")
		return
	}
	if err := s.Store.SetLicense(r.Context(), email, version, *in.Accept, s.now()); err != nil {
		s.memberErr(w, email, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "license": *in.Accept})
}

// handleMail turns the member's mail on publish on or off.
func (s *Service) handleMail(w http.ResponseWriter, r *http.Request) {
	email, ok := s.session(w, r)
	if !ok {
		return
	}
	var in struct {
		On *bool `json:"on"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.On == nil {
		writeErr(w, http.StatusBadRequest, "on is true or false")
		return
	}
	if err := s.Store.SetMail(r.Context(), email, *in.On); err != nil {
		s.memberErr(w, email, err)
		return
	}
	// Mail on again: the provider's own lists, where it keeps the
	// address off, follow.  A provider that cannot be reached is
	// logged: the member's word stands here, and the mail that bounces
	// again says so.
	if u, ok := s.Provider.(Unsuppressor); ok && *in.On {
		if err := u.Unsuppress(r.Context(), email); err != nil {
			s.logf("populi: %s turned mail on, but %s still keeps the address off: %v", email, s.Provider.Name(), err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mail": *in.On})
}

// handleDelete flags the member's account to be deleted: from now they
// read nothing and get no mail; the administrator locks the signet
// account.
func (s *Service) handleDelete(w http.ResponseWriter, r *http.Request) {
	email, ok := s.session(w, r)
	if !ok {
		return
	}
	var in struct {
		Confirm bool `json:"confirm"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !in.Confirm {
		writeErr(w, http.StatusBadRequest, `send {"confirm": true} to ask for the account to be deleted`)
		return
	}
	if err := s.Store.RequestDelete(r.Context(), email, s.now()); err != nil {
		s.memberErr(w, email, err)
		return
	}
	// Leaving ends the subscription at once, with no refund.
	if m, err := s.Store.Get(r.Context(), email); err == nil {
		s.cancelBilling(r.Context(), m)
	}
	s.logf("populi: %s asked for their account to be deleted: lock it in signet", email)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Service) memberErr(w http.ResponseWriter, email string, err error) {
	if errors.Is(err, ErrNoMember) {
		writeErr(w, http.StatusNotFound, "this account is not a member")
		return
	}
	s.logf("populi: %s: %v", email, err)
	writeErr(w, http.StatusInternalServerError, "the member could not be written")
}

// --- unsubscribing from a link in mail -------------------------------------

const pageCSP = "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"

func (s *Service) writePage(w http.ResponseWriter, code int, title, body string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", pageCSP)
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(code)
	fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>%s</title>
<style>body{font:1.05rem/1.5 system-ui,sans-serif;max-width:32rem;margin:3rem auto;padding:0 1rem}button{font:inherit;padding:.5rem 1rem}</style>
</head><body><main><h1>%s</h1>%s</main></body></html>
`, html.EscapeString(title), html.EscapeString(title), body)
}

// handleUnsubscribePage shows the page a mail's unsubscribe link opens:
// a button, since opening a link must not unsubscribe (mail scanners
// open links).
func (s *Service) handleUnsubscribePage(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	if _, err := s.Store.ByKey(r.Context(), key); err != nil {
		s.writePage(w, http.StatusNotFound, "This link does not work", "<p>The link is not one this site gave, or no longer is.</p>")
		return
	}
	s.writePage(w, http.StatusOK, "Stop the mail", `<p>Stop the mail this site sends when it publishes?</p>
<form method="post"><input type="hidden" name="key" value="`+html.EscapeString(key)+`"><button type="submit">Stop the mail</button></form>`)
}

// handleUnsubscribe turns the mail off: the page's button posts the key
// as a form field; a mail program's one click (RFC 8058) posts
// "List-Unsubscribe=One-Click" to the link, the key in its query.
func (s *Service) handleUnsubscribe(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := r.ParseForm(); err != nil {
		s.writePage(w, http.StatusBadRequest, "This link does not work", "<p>The request was not understood.</p>")
		return
	}
	key := r.PostForm.Get("key")
	if key == "" {
		key = r.URL.Query().Get("key")
	}
	m, err := s.Store.Unsubscribe(r.Context(), key)
	switch {
	case errors.Is(err, ErrNoMember):
		s.writePage(w, http.StatusNotFound, "This link does not work", "<p>The link is not one this site gave, or no longer is.</p>")
		return
	case err != nil:
		s.logf("populi: unsubscribe: %v", err)
		s.writePage(w, http.StatusInternalServerError, "Not done", "<p>Something went wrong; try again later.</p>")
		return
	}
	s.logf("populi: %s unsubscribed from a mail's link", m.Email)
	s.writePage(w, http.StatusOK, "No more mail", "<p>This site will not mail you when it publishes. You can turn it on again on your account page.</p>")
}
