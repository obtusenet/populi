# populi

Populi gives a [scribe](https://github.com/obtusenet/scribe) site
members: readers who sign in, sign up for a membership level, and read
the pages written for their level.  It is scribe's members' add-on
(`scribe-addons(5)`): a directory in the site's content repository,
`addons/populi`, which scribe builds the site with, and a program,
`populi`, the member service, which the web server, the site's pages
and scribe's editor ask.

A site that only wants a static site does not need it; scribe works
the same without it.

What it does:

- **Levels:** a page names in its `access` the levels that may read it;
  a level may include others (`vip` including `basic` gets the `basic`
  pages too).  Scribe builds those pages into the members' directory,
  and the web server asks populi, page by page, whether the reader's
  level reaches it.
- **Members** sign in at a signet of their own, become members of the
  site, accept its license, turn mail on or off, and ask to be deleted,
  on the site's own pages.
- **Mail:** a page's first publish is mailed to the members who can
  read it and turned mail on, through the system's `sendmail` or
  Mailgun, each message with its own unsubscribe link; bounces are
  recorded.
- **Administration:** a panel, apart from the editor, for the editors
  whose session has the claim `members: admin`.
- **A base for other add-ons:** a comment service, say, uses populi's
  check and its database rather than keeping members of its own.

## Requirements

- scribe 0.31.0 or newer, for the site;
- a [signet](https://github.com/obtusenet/signet) for the members, apart
  from the editors' one;
- Go and a C compiler to build: populi keeps its members in SQLite
  through mattn/go-sqlite3, which needs cgo.

## Building

```
make build        # bin/populi
make test         # Go tests, the hooks, the shell examples, license headers
make vet
make e2e          # with a real scribe: SCRIBE=/path/to/scribe
make admin-check  # the admin panel in a headless browser (Playwright)
make pages-check  # the pages' script in a headless browser (Playwright)
make sandbox-check STRIPE_KEY=file  # payment against a Stripe sandbox, on Stripe's pages
make sbom         # sbom.spdx.json and THIRD-PARTY-NOTICES, after a dependency changes
make release VERSION=x.y.z
```

The Go dependencies are vendored; the build needs no network.

## Packages

There are packages for OpenBSD (7.9 and 8.0), FreeBSD 15 and Debian 13
(amd64), built from the release's tarball (`make distfile`) with the
tests run as part of the build:

| System | Build | Configuration | Service |
|---|---|---|---|
| OpenBSD | `make pkg-openbsd OBSDBOX=…` | `/etc/populi/populi.yaml` | `rcctl enable populi` |
| FreeBSD | `make pkg-freebsd FBSDBOX=…` | `/usr/local/etc/populi/populi.yaml` | `sysrc populi_enable=YES` |
| Debian | `make pkg-debian`, `make debian-check` | `/etc/populi/populi.yaml` | `systemctl enable --now populi` |

Each installs the program, the manual pages, the documents, the
examples and a sample configuration, and runs populi as scribe's user,
`_scribe` (uid and gid 620), declared as scribe's packages declare it,
so either may be installed first.  None sets up a site or starts the
service.  `packaging/<system>/README.md` says how each is built.
`make web-servers-check` runs the members' web server examples against
a real scribe, signet and populi (`SCRIBE_SRC`, `SIGNET_SRC`).

## Setting up a site

`populi-setup(7)`, SETTING UP, lists the steps in order: the members' signet,
`populi init <content>` (which writes `addons/populi`, for the
administrator to change and commit), the license, `populi serve` with
`/etc/populi/populi.yaml`, the web server, the hooks, and the panel.
`examples/populi.yaml` and `examples/signet/signet-members.yaml` start
the two configurations.

### The add-on

`populi init` writes `addons/populi` into the content repository:

```
addons/populi/
  addon.yaml        what scribe reads (scribe-addons(5))
  membership.yaml   the levels, and the rest of the membership
  pages/*.md        the words of the pages members are sent to
  templates/*.html  what the themes write of members
```

`addon.yaml` names the members' directory (`restricted: dir`,
`members`), the pages members are sent to by role (sign in, sign out,
their account, subscribe, and an optional license), and the editor's
fields.  `membership.yaml`:

| `membership.yaml` | Default | Meaning |
|---|---|---|
| `levels` | none, required | The levels, in the order the editor offers them: `name` (what a page names), `label`, `includes` (the levels whose pages this one gets too), `paid` (its monthly price is the payment provider's; a member has it while paid for, or given by an administrator) |
| `free` | none | The level of a member without a current paid level (not paid yet, or the subscription ended); an unpaid level.  None: such a member reads no members' pages |
| `service` | `/membership` | Where the pages' script finds the member service: a path on the site's host |
| `signet` | `/account` | Where the members' signet is on the site's host (its `base_path`) |
| `register` | `true` | Whether readers may create their own account at the members' signet; `false` and nothing offers it |
| `mail.types` | none | The page types, by name (not the editor's label), whose first publish is mailed to the members; a page with the flag `nomail` is not |
| `addons` | none | Add-ons whose settings the member's page shows, a section each: `name`, `label`, `settings` (a path on the site's host) |

### The member service

`populi serve` keeps the members in a SQLite database of its own: name,
level, the license they accepted, mail on or off, and a request to be
deleted.  Signet authenticates; a member is the signet account of the
same address.  It answers the web server's question (may this session
open this page?) for Caddy and nginx, and serves the members' files
itself for OpenBSD's httpd, which cannot ask
(`examples/web-servers/*-levels*`).  The site's pages use its API to
sign up, accept the license, turn mail on or off, and ask to be
deleted; a mail's unsubscribe link needs no sign-in.  It also serves
the pages' script, and tells scribe's editor the levels and who can
read a page.  It runs as scribe's user, which can read the content
repository and the built site.  `populi(8)` describes its settings.

### The pages

**The members' pages** have the add-on's words
(`addons/populi/pages/`) until the site publishes a page of the slug
to give its own (the license is always the site's).  The theme's
`templates/addons/populi.html` writes them, with links to signet that
work without JavaScript, and the member service's script puts in their
place what each is for: signing in and becoming a member, signing out,
the member's settings and leaving, why a page did not open, and the
license.  `examples/signet/signet-theme.sh` gives signet's own pages
the site's name and colours.

**Every list shows the members' pages** (the front page, the tag pages,
the feed), by their title, description and picture, never their text,
marked; the sitemap leaves them out.  A reader who opens one is sent to
sign in, or to the subscribe page; a member reads it.  Levels come and
go in `membership.yaml` without a page's address changing.

### The web server

Who may open a page is the web server's to enforce, asking populi,
since scribe does not serve the site.  `Caddyfile-levels` and
`nginx-levels.conf` ask populi by forward-auth, and `httpd-levels.conf`
hands the members' directory to it over FastCGI, one rule for every
level: a visitor who is not signed in goes to the sign-in page and
comes back, and one without the level goes to the subscribe page.
Populi decides from the `.access.json` scribe's build writes.

### The hooks

In `examples/hooks`, for scribe's `hooks/<event>.d/` behind its
`run-parts` (`scribe-hooks(8)`): `populi-levels` refuses to publish a
page for a level the site does not have, and `populi-mail` mails the
members who turned mail on and can read the page, through
`populi mail-publish`.  Each runs `populi` from the PATH, or
`POPULI_COMMAND`, with `POPULI_CONFIG` as its `--config` when set.

### Mail

Mail goes out on a page's first publish, only for the page types
`mail: types` names (none: nothing is mailed), and not for a page with
the flag `#nomail`; the editor's page details say which it is.  The
messages are queued in the member database and sent through
`mail.provider`: the system's `sendmail`, or Mailgun's API.  Bounces
come back to an address of each message's own (`mail.bounces`, handed
to `populi bounce` by the mail service) or from Mailgun's event log; an
address that bounced, or whose member reported the mail as spam, is
mailed no more until the member, or the administrator in the panel,
says it works again.  `examples/mail/mail-check` checks the domain's
records, and `populi check` warns of a From address DMARC would fail.

### Payment

Paid levels, by the month, through Stripe (new in populi 0.2.0, tried
against Stripe's sandbox).  A member pays on Stripe's Checkout page,
and changes level or card, sees their payments, or cancels on Stripe's
customer portal; populi never sees a card and keeps no amounts.  An
upgrade is charged its prorated difference at once; a downgrade or a
cancel waits for the renewal date.  A paid level is a member's while
their subscription is current (a failed renewal keeps it for
`payment.grace`, 72h), or when an administrator gave it in the panel;
otherwise they read as the `free` level.  `populi serve` reads Stripe's
events every `payment.poll`, and `populi payment sync` reads every
subscription again.  The account page shows the paid level and when it
renews or ends; the panel shows each member's payment and Stripe's
events.

Setting it up, in order (`populi-stripe(7)`):

1. In Stripe, a product per paid level with a monthly price whose
   **lookup key** is the level's name.  The product's description is
   shown under the level on the pages.
2. The customer portal: switch plan (the paid levels' prices), prorate
   and invoice immediately, downgrades and cancels at the end of the
   billing period.
3. A restricted key with the permissions `populi-stripe(7)` lists, in
   `/etc/populi/stripe.key` (root:_scribe 0640).
4. `paid: yes` and `free:` in `membership.yaml`; the `payment:` section
   in `populi.yaml`; `populi check`; restart.
`populi-stripe(7)`.

### Administration

A panel of populi at `<service>/admin/`, apart from the editor: the
members and their levels, adding one, the accounts that asked to be
deleted (lock each in the members' signet, then mark it), and removing
a record.  Its users are editors, signed in to the editors' signet,
whose session has the claim `members: admin`.  Set `admin:` in
`populi.yaml` to have it; `examples/apps/members.yaml` puts it in
scribe's apps bar.

### Other add-ons

A comment service, say, builds on populi rather than keeping members of
its own: signet says who the reader is, populi's check says whether they
may read a page, it keeps its own tables in the member database, and it
can have a section of settings on the member's page (`addons` in
`membership.yaml`).  `populi-setup(7)`, ADD-ONS, is the contract.

## Upgrading from scribe-members

Before scribe 0.31.0 the member service was `scribe-members`, part of
scribe, and a site's membership was in `site.yaml`.  `populi-setup(7)`,
MOVING A SITE, lists the steps.  `populi migrate -n <content>` shows,
and `populi migrate <content>` does, the move of the levels and the
membership section into `addons/populi`, and lists what is left by
hand: a theme of the site's own, the hooks, and
`/etc/scribe/members.yaml` to `/etc/populi/populi.yaml` (unchanged but
for its paths).  The database stays where it is.

## Documentation

| What | Where |
|---|---|
| A site with members: setting up, the add-on, the pages, the web server, mail, add-ons | `man/populi-setup.7` |
| The program, its settings, its API | `man/populi.8` |
| Setting up a provider: Stripe, Mailgun, the system's mail service | `man/populi-stripe.7`, `man/populi-mailgun.7`, `man/populi-sendmail.7` |
| How it works and why | `docs/DESIGN.md` |
| The add-on contract it keeps | scribe's `scribe-addons(5)` |

## Written by AI

Populi's code, tests and documentation were written by an AI model:
Anthropic's Claude, working through Claude Code.  A person directed the
work: they decided what it should do and how it should behave, reviewed
the changes, and used it on real systems with real browsers.  The tests
are how the behaviour is checked.  It keeps readers' addresses and
decides who reads what, so review it before you rely on it, and report
problems.

## License

MIT; see `LICENSE`.  Copyright (c) 2026 Obtuse Networking LLC.  Other
projects' code keeps its own license; see `THIRD-PARTY-NOTICES` and
`sbom.spdx.json`.

<!-- Copyright (c) 2026 Obtuse Networking LLC
     SPDX-License-Identifier: MIT -->
