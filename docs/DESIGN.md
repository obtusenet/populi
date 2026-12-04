# How populi works, and why

This is the design of populi, scribe's members' add-on: what it is made
of, the rules each part keeps, and the reasons for them.  The manual
pages are the reference for using it (`populi-setup(7)`, `populi(8)`); this
document is for someone changing it.  Scribe's `docs/DESIGN.md`, Add-ons,
says why members are an add-on at all.

## The shape

- **A program apart from scribe.**  Scribe is a static site generator,
  and a site that wants only that gets only that.  Populi is its own
  repository, program and process; it imports nothing of scribe's.
  What the two share is files, the contract of `scribe-addons(5)`: the
  add-on's directory in the content repository, which both read, and
  the built site's `.access.json`, which scribe writes and populi reads.
  Scribe tells populi of a publish through hooks; populi tells scribe's
  editor the levels through the add-on's fields.
- **Its own copies, not scribe's packages.**  The signet session check,
  the listeners (HTTP and FastCGI) and the reading of `site.yaml` and
  front matter are populi's own (`internal/signet`, `internal/serve`,
  `internal/content`), small and changed on their own.  Only what populi
  needs of a page is read (title, template, access, flags, dates), and
  leniently: scribe checks the rest.  `addon.yaml` is populi's own file
  and read strictly, as scribe reads it.
- **Settings of the machine, settings of the site.**
  `/etc/populi/populi.yaml` is the machine's: addresses, keys, the
  database, mail delivery.  `addons/populi/membership.yaml`, in the
  content repository, is the site's: the levels, the mail types, the
  addresses on the site's host; it is committed with the site, and the
  templates read it too.

## Members pages

A site with the members' add-on (`addons/populi`, see Add-ons) has
membership levels, and a page can name the levels that may read it.
The build writes such a page once, into the add-on's restricted
directory, and the web server guards the directory by asking the
member service, page by page, whether the session's level reaches it.

- **One site, not a copy per level.**  Until scribe 0.28.0 a page was copied
  into a directory per level that could read it, so that the web
  server's rule was a path prefix per level.  But which copy a reader
  saw followed the address, not the session: a signed-in member who
  clicked the masthead, or opened `/`, was on the public site, without
  their pages.  Now every page is written once, the members' pages in
  `/members/` whatever their levels, and every list shows them, marked,
  without their text (as Ghost did for the site this was made for).
  The address of a page no longer depends on the levels, so levels
  come and go in the add-on's `membership.yaml` alone.
- **The build says, the member service decides.**  The build writes
  `/members/.access.json`, each page's levels, swapped in with the
  site, so the member service decides from the site being served, not
  from pages that may not be built yet.  A dotfile: never served.
- **A picture in public.**  A list that shows a picture of each page
  would show a broken one for a members page; the page's first image is
  written public as well.  Its other files stay with it.
- **The web server enforces, the member service decides.**  Scribe
  does not serve the site, and nothing about who may read a page
  depends on the editor running.  The site stays files; populi
  answers the question from its database (signet saying who the session
  is), and the web server enforces it, by forward-auth, or for httpd by
  handing the members' directory to it.  With either down, nothing
  opens.
- **A redirect to the subscribe page.**  A reader without the level is
  sent to a page the site publishes, which can say how to join.  The
  web server sends it, since only it knows the answer.
- **The add-on's directory is the switch.**  Until scribe 0.31.0 it was
  `site.yaml`'s `membership: enabled`.  A page with `access` on a site
  without the add-on is refused and stops the build, rather than going
  anywhere by default, so removing members can never put their pages on
  the public site.
- **The pages members are sent to have the add-on's words, and the
  site's win** (sign in, sign out, their account, subscribe).  Until
  0.27.0 the site had to write each; a site that does not care what
  they say should not have to.  A published page of the slug gives the
  words; the license alone has none of the add-on's, since its words
  are the agreement.  The theme writes them with links that work
  without JavaScript.
- **A member service apart from the editor.**  Members are kept by
  populi, its own program and process, so the editor's server
  never answers a member and a member's account can never reach it.
  Signet only authenticates; the service decides access from its
  database, read on every request, so a change of level, a declined
  license or a request to be deleted counts at once rather than at the
  next sign-in, as a claim fixed at sign-in would.  SQLite (through
  mattn/go-sqlite3, as signet uses) needs cgo; scribe stays without.
- **One database, shared with add-ons.**  Comments and other add-ons
  keep their own tables in the same file and read the members table;
  only the service writes it.  SQLite cannot enforce that, so it is a
  rule, and add-ons are trusted to keep it.
- **The members are managed by editors, not members.**  The panel is
  the member service's, apart from the editor, and its users come from
  the editors' signet with a claim of their own (`members: admin`), not
  a fourth role: a role is one value, and an unknown one is a
  contributor, so managing members is not tied to publishing.
- **Unsubscribing takes a button, not a link.**  Mail scanners open
  links; a page with a POST button, and the RFC 8058 one-click POST,
  are what unsubscribe.
- **The feed lists the members' pages, the sitemap does not.**  A feed
  reader cannot sign in, but its reader can, from the link; a crawler
  would only be sent to sign in.
- **Facts, not policy, for add-ons.**  Hooks are told a page's
  `access` and its address; what the names mean (who can read it, who
  is mailed) is the members' add-on's, and its own hooks act on them.

## Mail to the members

- **Opt-in by page type.**  Mail goes out on a first publish only for
  the types `membership.yaml`'s `mail: types` names, and not for a page with
  `#nomail`.  Until scribe 0.29.0 every first publish was mailed; a site that
  turns membership on should not start mailing its static pages.  A
  type is named as `theme.yaml` has it (until scribe 0.31.0 the build refused
  a name the theme lacked; the build no longer reads the add-on's
  settings, and the editor's i beside the tags says what is mailed).
- **Providers compiled in, chosen in `populi.yaml`.**  Go's plugin
  package is not on OpenBSD and is fragile elsewhere; a provider is one
  file implementing an interface and registering itself, so adding one
  changes nothing else.  The message is built by populi and
  handed over whole (Mailgun's `messages.mime`), so its unsubscribe
  link and headers are the same whoever delivers it.
- **The database is the authority.**  Mail on or off, the unsubscribe
  key and an address's state (bounced, complained) are the member
  database's; a provider's own lists are read into it and cleared from
  it, never the other way round, so changing providers loses nothing.
- **A queue, keyed on the publish.**  The hook queues a message per
  member under the page and its published text, so a hook run twice
  mails nobody twice; the service sends what is due and retries, for a
  day, what may pass.
- **A bounce address per message.**  With the system's mail service,
  each message goes out from `local+<token>@domain`; the bounce says
  which message, and whose, without reading anything else in it, which
  matters because bounce formats vary (OpenSMTPD's is not even a
  `multipart/report`).
- **Events are read, not received.**  Mailgun's event log is polled,
  re-reading the last half hour as Mailgun advises; webhooks would need
  a public address a test site may not have, and can come later.
- **Checks, not guesses, for deliverability.**  The first real send went
  to spam because the From domain's DMARC policy did not align with the
  sending domain; `populi check` warns of that, and
  `examples/mail/mail-check` works out SPF, DKIM and DMARC as a
  receiver would, as a script the administrator runs, outside the
  service.

## Payment

Since populi 0.2.0, with Stripe the one provider so far.

- **The provider hosts the money.**  The card form is Stripe's
  Checkout and the subscription's management (a new card, another
  level, cancelling) is Stripe's customer portal; populi never sees a
  card, and has no pages of its own for what the provider already
  does well.  A member pays, changes level or cancels at any time
  without an administrator.
- **Prices live in the provider, not in populi.**  `membership.yaml`
  says only which levels are paid; each paid level's monthly price in
  Stripe carries the level's name as its lookup key.  populi asks
  Stripe for those prices (the pages show Stripe's amount and the
  product's description)
  and tells a subscription's level from its price's product, one product
  per level.  A price changes in Stripe alone (a new price, the lookup
  key moved to it), members on the old price keep their level, and test
  and live prices never reach the content repository.
- **The provider's rules for changes, by configuration.**  An upgrade
  is charged its prorated difference at once and holds from then; a
  downgrade or a cancel waits for the renewal date, and the member
  keeps the level until then.  These are the portal's settings;
  populi follows the subscription's current price and status, so it
  holds no rules of its own about when a change counts.
- **Facts in the database, the level computed.**  The members table
  keeps what the provider said (customer, subscription, status, the
  period's end, the price's level) and what an administrator granted;
  the level that opens pages is computed at every request: an
  administrator's grant first; else the subscription's level while it
  is active, or past due within the grace after the period's end
  (`populi.yaml`, so a failed card is not an instant lock-out while the
  provider retries); else the site's free level (`membership.yaml`
  `free`); else nothing.  A member who has not paid, or whose
  subscription ended, falls to the free level, never to a paid one.
- **Paying is choosing.**  A current subscription to a paid level
  becomes the member's chosen level too, whether they chose it at
  sign-up or paid for it later from the account page, so the panel
  shows the level they pay for and, once it ends, the pages offer it
  again.  The panel shows the level read as beneath it when the two
  differ.
- **Read, not received.**  Events are polled from the provider's event
  list with a cursor, as mail events are: a test site behind NAT has no
  address the provider can reach.  Webhooks come later, beside polling,
  not instead.  An event is read only as "this subscription changed",
  and the subscription is then fetched in the API version populi pins:
  Stripe renders an event in the version current when it was made, and
  re-reading makes a missed or reordered event harmless.  A populi down
  longer than the provider keeps events (30 days for Stripe) re-reads
  its members' subscriptions.
- **The return is checked, not trusted.**  Coming back from Checkout,
  the page posts the session's id; populi fetches the session from
  Stripe and records it only if it is this member's and complete.  The
  member has the level at once, without waiting for a poll.
- **The pages show facts; the provider's pages change them.**  The
  account page says what the member pays for and until when, as last
  read, and offers to pay or to open the provider's portal; nothing in
  populi's pages changes a subscription.  The panel shows the same facts
  for every member, the customer at the provider and the events read,
  so an administrator can see why a member reads as they do.
- **populi makes the provider's customer**, one per member, before the
  first payment: the member and the customer are tied by id, not by an
  address that can change, and a test can make the customer on one of
  Stripe's test clocks to run months of renewals in minutes.  One the
  provider no longer has (deleted there, or a sandbox's once the key is
  live) is made again at the next payment, not treated as an error the
  member cannot get past.
- **An administrator may grant a paid level without payment.**  The
  grant is recorded as such (who, when), stands until the level is set
  again, and never touches the provider; the panel shows a
  subscription beside it, so a member who pays as well is seen.
- **Deleting an account cancels its subscription** at once, with no
  refund; refunds are the provider's dashboard's.
- **Plain HTTP, no provider library.**  populi makes seven calls to
  Stripe, form-encoded, with the API version pinned and an idempotency
  key on each create.  A vendored SDK would be larger than the code it
  saves and would move with the provider's releases, not populi's.
- **Providers compiled in, behaving alike.**  As for mail: an interface
  (start a payment, confirm a return, open the management page, cancel,
  read events), one file per provider, chosen in `populi.yaml`.
  PayPal and Square are expected later, and should look the same to
  the member and to populi as far as each provider allows.
- **Fail closed.**  A provider that cannot be reached grants and extends
  nothing: the member keeps the facts last read, a new payment cannot
  start (503), and the period's end, not populi's uptime, ends a paid
  level.  The key is a restricted one, with only the permissions these
  calls need, in a file others cannot read.


<!-- Copyright (c) 2026 Obtuse Networking LLC
     SPDX-License-Identifier: MIT -->
