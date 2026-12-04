// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

// Command populi is the member service of a scribe site
// (populi(8)): who is a member, at which level, and what they
// have agreed to and asked for.  Signet authenticates; this decides.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/syslog"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/obtusenet/populi/internal/content"
	"github.com/obtusenet/populi/internal/members"
	"github.com/obtusenet/populi/internal/serve"
	"github.com/obtusenet/populi/internal/signet"
	"github.com/obtusenet/populi/internal/version"
)

func usage() {
	fmt.Fprintf(os.Stderr, `usage: populi <command> [options]

commands:
  serve [--config FILE]   answer the web server and the site's pages
  check [--config FILE]   read the configuration, the site's membership and the database, and say what is wrong
  init CONTENT            write the add-on's directory, addons/populi, into a content repository
  migrate [-n] CONTENT    move a site's membership from site.yaml (scribe before 0.31.0) into addons/populi
  hook pre-publish [--config FILE]
                          refuse a page whose access names no level (a pre-publish hook)
  mail-publish [--config FILE]
                          mail the members about the page a post-publish hook is told of
  bounce --rcpt ADDRESS [--config FILE]
                          record the bounce on the standard input (from the mail service)
  payment sync [--config FILE]
                          read every member's subscription from the payment provider again
  version                 print the version

The configuration is %s unless --config names another
(populi(8)).
`, members.DefaultConfig)
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch os.Args[1] {
	case "version", "--version", "-V":
		fmt.Println("populi " + version.Version)
	case "serve", "check":
		fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
		path := fs.String("config", members.DefaultConfig, "the configuration file")
		fs.Parse(os.Args[2:])
		svc, listen, err := setup(*path)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		defer svc.Store.Close()
		if os.Args[1] == "check" {
			// The warnings were said by setup, as serve says them.
			if p := svc.Payment; p != nil {
				kind := "a secret"
				if svc.StripeKey.Restricted {
					kind = "a restricted"
				}
				fmt.Printf("populi: payment: %s, %s %s mode key; grace %s, events read every %s\n",
					p.Provider, kind, svc.StripeKey.Mode(), p.GraceFor(), p.PollEvery())
			}
			fmt.Println("populi: the configuration, the site's membership and the database are good")
			return
		}
		svc.Log.Printf("populi %s: %s on %s (%s)", version.Version, svc.Content, listen, serve.ProtocolFor(listen))
		go svc.RunMail(ctx, mailEvery)
		go svc.RunPayment(ctx)
		if err := serve.Run(ctx, listen, svc); err != nil {
			svc.Log.Fatalf("populi: %v", err)
		}
	case "init":
		if len(os.Args) != 3 {
			usage()
		}
		wrote, err := members.Init(os.Args[2])
		if err != nil {
			fmt.Fprintln(os.Stderr, "populi: init:", err)
			os.Exit(1)
		}
		for _, f := range wrote {
			fmt.Println("wrote", f)
		}
		fmt.Println("populi: change the levels in membership.yaml, then commit addons/populi (populi-setup(7))")
	case "migrate":
		args := os.Args[2:]
		dry := len(args) > 0 && args[0] == "-n"
		if dry {
			args = args[1:]
		}
		if len(args) != 1 {
			usage()
		}
		mig, err := members.Migrate(args[0], dry)
		if err != nil {
			fmt.Fprintln(os.Stderr, "populi: migrate:", err)
			os.Exit(1)
		}
		files := make([]string, 0, len(mig.Files))
		for f := range mig.Files {
			files = append(files, f)
		}
		slices.Sort(files)
		verb := "wrote"
		if dry {
			verb = "would write"
		}
		for _, f := range files {
			fmt.Println(verb, f)
		}
		fmt.Println(verb, "site.yaml, without access and membership")
		if dry {
			fmt.Printf("\n--- %s\n%s\n--- %s\n%s", "addons/populi/addon.yaml", mig.Files["addons/populi/addon.yaml"],
				"addons/populi/"+members.SettingsFile, mig.Files["addons/populi/"+members.SettingsFile])
			fmt.Printf("--- site.yaml\n%s", mig.SiteYAML)
		}
		fmt.Println("\nLeft to do (nothing is committed):")
		for _, n := range mig.Notes {
			fmt.Println("  - " + n)
		}
		fmt.Println("  - commit: git add addons/populi site.yaml && git commit")
	case "hook":
		if len(os.Args) < 3 || os.Args[2] != "pre-publish" {
			usage()
		}
		fs := flag.NewFlagSet("hook", flag.ExitOnError)
		path := fs.String("config", members.DefaultConfig, "the configuration file")
		fs.Parse(os.Args[3:])
		os.Exit(prePublish(*path))
	case "mail-publish":
		fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
		path := fs.String("config", members.DefaultConfig, "the configuration file")
		fs.Parse(os.Args[2:])
		os.Exit(mailPublish(ctx, *path))
	case "payment":
		if len(os.Args) < 3 || os.Args[2] != "sync" {
			usage()
		}
		fs := flag.NewFlagSet("payment sync", flag.ExitOnError)
		path := fs.String("config", members.DefaultConfig, "the configuration file")
		fs.Parse(os.Args[3:])
		os.Exit(paymentSync(ctx, *path))
	case "bounce":
		fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
		path := fs.String("config", members.DefaultConfig, "the configuration file")
		rcpt := fs.String("rcpt", "", "the address the bounce was sent to (the mail service's %{rcpt})")
		fs.Parse(os.Args[2:])
		os.Exit(bounce(ctx, *path, *rcpt))
	default:
		usage()
	}
}

// paymentSync reads every member's subscription from the payment
// provider again and says what changed.
func paymentSync(ctx context.Context, path string) int {
	svc, _, err := setup(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer svc.Store.Close()
	r, err := svc.SyncPayments(ctx)
	fmt.Printf("populi: payment sync: %d subscriptions read, %d changed, %d could not be read\n", r.Read, r.Changed, r.Failed)
	if err != nil {
		fmt.Fprintln(os.Stderr, "populi: payment sync:", err)
		return 1
	}
	return 0
}

// mailEvery is how often the service sends what the mail queue has
// due: messages to send again, and any mail-publish left.
const mailEvery = 30 * time.Second

// mailPublish mails the members about the page in a post-publish hook's
// environment (scribe-hooks(8)): SCRIBE_SLUG, SCRIBE_TITLE,
// SCRIBE_DESCRIPTION and SCRIBE_URL, to the members whose level can read
// it (its access, as the page says it), when the page's type is one
// membership.yaml's mail: types names and it has no nomail
// flag.  It queues the messages and sends them, and says what became of
// them; one that failed for good is told on the standard error, and the
// exit status is 1.  One that may go later is left to the service.
func mailPublish(ctx context.Context, path string) int {
	cfg, err := members.LoadConfig(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	site, err := members.LoadSite(cfg.Content)
	if err != nil {
		fmt.Fprintf(os.Stderr, "populi: %v\n", err)
		return 1
	}
	if !site.MembershipOn() {
		fmt.Println("populi: the site has no addons/populi: nobody mailed")
		return 0
	}
	slug := os.Getenv("SCRIBE_SLUG")
	if slug == "" {
		fmt.Fprintln(os.Stderr, "populi: mail-publish: SCRIBE_SLUG is not set: run it from a post-publish hook")
		return 1
	}
	// What is mailed is the page as it is published.
	raw, err := os.ReadFile(filepath.Join(cfg.Content, "pages", slug+".md"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "populi: mail-publish: %v\n", err)
		return 1
	}
	fm, err := content.ParsePage(raw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "populi: mail-publish: %v\n", err)
		return 1
	}
	typ := fm.Template
	if typ == "" {
		typ = "page"
	}
	switch {
	case !site.MailsType(typ):
		fmt.Printf("populi: %s is not mailed: its type %q is not in membership.yaml's mail: types\n", slug, typ)
		return 0
	case slices.Contains(fm.Flags, members.NoMailFlag):
		fmt.Printf("populi: %s is not mailed: it has the flag %s\n", slug, members.NoMailFlag)
		return 0
	case fm.Access != nil && len(site.Reach(fm.Access)) == 0:
		// A page for members whose levels are none of the site's: no
		// member can read it, so nobody is told of it.
		fmt.Printf("populi: %s is not mailed: its access names no level of the site\n", slug)
		return 0
	}
	prov, err := members.NewProvider(cfg.Mail)
	if err != nil {
		fmt.Fprintf(os.Stderr, "populi: %v\n", err)
		return 1
	}
	store, err := members.Open(cfg.Database)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer store.Close()
	// The publish: the page and the text it was published with, so
	// that a hook run twice mails nobody twice.
	sum := sha256.Sum256(raw)
	key := slug + ":" + hex.EncodeToString(sum[:16])
	p := members.Published{
		Slug:        slug,
		Title:       os.Getenv("SCRIBE_TITLE"),
		Description: os.Getenv("SCRIBE_DESCRIPTION"),
		URL:         os.Getenv("SCRIBE_URL"),
		Reach:       members.LevelNames(site.Reach(fm.Access)),
	}
	d := members.MailPublished(ctx, store, cfg.Content, site, cfg.Mail, prov, members.GraceOf(cfg.Payment), key, p, time.Now())
	for _, e := range d.Errors {
		fmt.Fprintln(os.Stderr, "populi:", e)
	}
	fmt.Printf("populi: %s: queued %d, sent %d, to send again %d, failed %d (%s)\n",
		slug, d.Queued, d.Sent, d.Retrying, d.Failed, prov.Name())
	if d.Failed > 0 || len(d.Errors) > d.Retrying {
		return 1
	}
	return 0
}

// prePublish is the pre-publish hook (scribe-hooks(8)): it refuses a
// page whose access (SCRIBE_ACCESS) names a level the site does not
// have, which nobody could read.  What it prints is what the editor
// shows.  A public page, or a site without the add-on, passes.
func prePublish(path string) int {
	access := strings.Fields(os.Getenv("SCRIBE_ACCESS"))
	if len(access) == 0 {
		return 0
	}
	content := os.Getenv("SCRIBE_CONTENT")
	if content == "" {
		cfg, err := members.LoadConfig(path)
		if err != nil {
			fmt.Println(err)
			return 1
		}
		content = cfg.Content
	}
	site, err := members.LoadSite(content)
	if err != nil {
		fmt.Printf("the site's membership does not load: %v\n", err)
		return 1
	}
	if !site.MembershipOn() {
		return 0
	}
	if err := site.CheckAccess(access); err != nil {
		fmt.Println(err)
		return 1
	}
	return 0
}

// exTempFail asks the mail service to keep the bounce and hand it over
// again later (sysexits(3) EX_TEMPFAIL).
const exTempFail = 75

// bounce records the bounce on the standard input, sent to rcpt, as the
// mail service hands it over (populi(8), BOUNCES).  What it did
// goes to syslog.  A bounce for an address that is no message's is
// dropped: a bounce is never bounced.  A database that cannot be read is
// EX_TEMPFAIL, so the mail service tries again.
func bounce(ctx context.Context, path, rcpt string) int {
	logger := log.New(os.Stderr, "populi: ", 0)
	if w, err := syslog.New(syslog.LOG_MAIL|syslog.LOG_INFO, "populi"); err == nil {
		logger = log.New(w, "", 0)
		defer w.Close()
	}
	cfg, err := members.LoadConfig(path)
	if err != nil {
		logger.Printf("bounce: %v", err)
		return exTempFail
	}
	store, err := members.Open(cfg.Database)
	if err != nil {
		logger.Printf("bounce: %v", err)
		return exTempFail
	}
	defer store.Close()
	rep, state, err := members.HandleBounce(ctx, store, rcpt, os.Stdin, time.Now())
	switch {
	case errors.Is(err, members.ErrNotABounceAddress):
		logger.Printf("bounce to %s: no message sent has that address: dropped", rcpt)
		return 0
	case err != nil:
		logger.Printf("bounce to %s: %v", rcpt, err)
		return exTempFail
	case rep.Kind == "":
		logger.Printf("bounce to %s: no failure (%s)", rcpt, rep.Detail)
	default:
		logger.Printf("bounce to %s: %s (%s): the address is %s", rcpt, rep.Kind, rep.Detail, state)
	}
	return 0
}

// setup reads the configuration, opens the database and checks site.yaml,
// so that a mistake shows when the service starts, not on the first
// request.
func setup(path string) (*members.Service, string, error) {
	cfg, err := members.LoadConfig(path)
	if err != nil {
		return nil, "", err
	}
	site, err := members.LoadSite(cfg.Content)
	if err != nil {
		return nil, "", fmt.Errorf("populi: %w", err)
	}
	logger := log.New(os.Stderr, "", log.LstdFlags)
	for _, w := range site.Warnings {
		logger.Printf("populi: %s", w)
	}
	for _, w := range cfg.Mail.Warnings() {
		logger.Printf("populi: warning: %s", w)
	}
	var stripeKey members.StripeKey
	if p := cfg.Payment; p != nil && p.Stripe != nil {
		if stripeKey, err = p.Stripe.Key(); err != nil {
			return nil, "", fmt.Errorf("populi: %w", err)
		}
	}
	for _, w := range members.PaymentWarnings(cfg.Payment, stripeKey, site) {
		logger.Printf("populi: warning: %s", w)
	}
	if !site.MembershipOn() {
		logger.Printf("populi: %s has no addons/populi: every request is refused until it has (populi init)", cfg.Content)
	}
	key, err := cfg.Signet.APIKey()
	if err != nil {
		return nil, "", fmt.Errorf("populi: %w", err)
	}
	store, err := members.Open(cfg.Database)
	if err != nil {
		return nil, "", err
	}
	v := signet.New(cfg.Signet.ValidateURL, cfg.Signet.Cookie, key, cfg.Signet.Timeout, cfg.Signet.CacheFor(), cfg.Signet.VerifiesTLS())
	prov, err := members.NewProvider(cfg.Mail)
	if err != nil {
		store.Close()
		return nil, "", fmt.Errorf("populi: %w", err)
	}
	svc := &members.Service{Content: cfg.Content, Out: cfg.Out, Store: store, Signet: v, Log: logger,
		Mail: cfg.Mail, Provider: prov, Payment: cfg.Payment, StripeKey: stripeKey}
	if a := cfg.Admin; a != nil {
		akey, err := a.APIKey()
		if err != nil {
			store.Close()
			return nil, "", fmt.Errorf("populi: %w", err)
		}
		svc.Admins = signet.New(a.ValidateURL, a.Cookie, akey, a.Timeout, a.CacheFor(), a.VerifiesTLS())
		svc.AdminLogin = a.Login
		svc.AppsBar = a.AppsBar
	}
	if svc.PayProvider, err = members.NewPayProvider(cfg.Payment); err != nil {
		store.Close()
		return nil, "", fmt.Errorf("populi: %w", err)
	}
	return svc, cfg.Listen, nil
}
