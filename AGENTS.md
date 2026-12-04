# AGENTS.md: populi

Instructions for AI agents (and people) working on populi, scribe's
members' add-on.  `docs/CONTRIBUTING.md` gives the same rules.

Populi is one Go program, `populi`, the member service of a scribe
site, and the add-on's directory it writes into a site's content
repository (`addons/populi`).  It imports nothing of scribe's: the two
share files, the contract of scribe's `scribe-addons(5)`.

## Where things are

| What | Where |
|---|---|
| What populi is, setting it up | `README.md` |
| How it works and why | `docs/DESIGN.md` |
| A site with members: the add-on, the pages, the web server, mail, add-ons | `man/populi-setup.7` |
| The program, its settings, its API | `man/populi.8` |
| Setting up a provider: Stripe, Mailgun, the system's mail service | `man/populi-stripe.7`, `man/populi-mailgun.7`, `man/populi-sendmail.7` |
| Pull requests, rules | `docs/CONTRIBUTING.md` |

## Layout

```
cmd/populi/            the command: serve, check, init, hook, mail-publish, bounce
internal/
  members/             the service: the site's membership, the database,
                       the API, mail, bounces, the admin panel
    skeleton/          what populi init writes into addons/populi
    static/members.js  the pages' script, served at <service>/members.js
    admin/             the admin panel
  content/             reading the content repository's files
  signet/              the session check against signet
  serve/               the HTTP and FastCGI listeners
  version/             the version, set at link time by the packages
  sbom/                the check that the bill of materials is current
examples/              populi.yaml, the hooks, web servers, signet, mail, apps
man/                   manual pages (mdoc)
packaging/             OpenBSD and FreeBSD ports, Debian
scripts/               test, release and package scripts
vendor/                Go dependencies; populi builds with no network
```

## Build and test

```sh
make build         # bin/populi; needs cgo and a C compiler (SQLite)
make test          # Go tests, the hooks, the shell examples, license headers
make vet
make e2e           # with a real scribe (SCRIBE=...); skipped without one
make admin-check   # the admin panel in a headless browser (Playwright)
make pages-check   # the pages' script, members.js, likewise
make sandbox-check STRIPE_KEY=file   # payment against a real Stripe sandbox
```

The package targets (`make pkg-openbsd`, `pkg-freebsd`, `pkg-debian`,
`debian-check`, `web-servers-check`) are described in
`packaging/<system>/README.md`; the boxes are `OBSDBOX` and `FBSDBOX`,
on the make line or in an untracked `local.mk`.

## Rules

- Every file carries the license header; documentation is updated in
  the same change.
- Import nothing of scribe's.  What populi needs of a site it reads
  from the content repository's files; a change to the contract is a
  change to scribe's `scribe-addons(5)` first.
- The README's `membership.yaml` table repeats `populi-setup(7)` on purpose:
  a setting changed in one is changed in the other.

## Behaviour that must not regress

- **Fail closed:** without `addons/populi` every request is 503 and
  nothing of the members' directory opens; a page whose access names no
  level of the site opens to nobody and is mailed to nobody.
- **Cross-site requests:** a request other than GET or HEAD from
  another origin is refused with 403.
- **Configuration:** an unknown key is an error, in `populi.yaml` and
  `membership.yaml`.  A key file that others can read is refused.
- **The members table** is written by populi alone; add-ons read it.
- **Mail:** a publish is mailed at most once to each member (the queue
  is keyed on the page and its text); unsubscribing takes a POST.

<!-- Copyright (c) 2026 Obtuse Networking LLC
     SPDX-License-Identifier: MIT -->
