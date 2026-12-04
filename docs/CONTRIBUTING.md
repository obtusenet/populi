# Contributing to populi

Pull requests and issues are welcome.  Contributions are accepted under
the MIT license (`LICENSE`), as the rest of populi is.

## Before a pull request

1. **Open an issue first for anything large:** a new feature, setting,
   dependency or change of behaviour.  `docs/DESIGN.md` says how populi
   works and why.
2. **Build and test:** `make test`, `make vet` and `make e2e` (with a
   scribe: `SCRIBE=/path/to/scribe`) must pass.  Add a test for what you
   change.  A change to the admin panel also needs `make admin-check`,
   and one to the pages' script (`members.js`) `make pages-check` (node
   and Playwright).  A change to payment also needs `make sandbox-check
   STRIPE_KEY=...` against a Stripe sandbox set up as
   `populi-stripe(7)` says.  If you touch a package, a web server example
   or the listener and have the boxes, run its target
   (`packaging/<system>/README.md`, `make web-servers-check`).
3. **Update the documentation in the same change:** `man/populi.8` for
   the program, its settings and its API; `man/populi-setup.7` for a site's
   side (the add-on, the pages, the web server, mail);
   `man/populi-<provider>.7` for setting up a mail or payment provider
   and its settings (a new provider gets a page of its own); `README.md` for
   what an administrator sees; `docs/DESIGN.md` when a rule or a reason
   changes.
4. **Every file carries the license header** (`scripts/licensecheck.sh`).
5. **One topic per pull request,** with what changes, why, and how you
   tested it.

## The contract with scribe

Populi and scribe share files, not code: the add-on's directory
(`scribe-addons(5)`), the hooks' environment (`scribe-hooks(8)`), and
the built site's `.access.json`.  A change that needs scribe to do
something new is proposed to scribe first.

<!-- Copyright (c) 2026 Obtuse Networking LLC
     SPDX-License-Identifier: MIT -->
