# The FreeBSD port for populi

A FreeBSD port for populi, built for FreeBSD 15 the way scribe's is:
from the release's tarball, with the Go modules (SQLite's C sources
among them) vendored, and the tests run before the build.

```
make distfile
make pkg-freebsd FBSDBOX=user@host
```

`scripts/pkg-freebsd.sh` builds in an overlay, `~/populi-port` on the
box, as the box's user; `/usr/ports` is read and never changed.  The
overlay has its own UIDs and GIDs files with `_scribe` (620): populi
runs as scribe's user, and the port declares it as scribe's does.
`portlint` and the stage QA run too.  The package lands in
`dist/freebsd-<release>/`.  A test of unreleased work:

```
./scripts/predist.sh 0.1.0beta1
make pkg-freebsd FBSDBOX=user@host VERSION=0.1.0beta1
```

It installs `/usr/local/sbin/populi`, the rc script `populi`
(`populi_enable`, `populi_config`), the sample
`/usr/local/etc/populi/populi.yaml.sample`, the manual pages, and with
the DOCS and EXAMPLES options the documents and examples.

The pkg message is not in UCL, so pkg shows it on the first install
only; scribe's has the same warning.

<!-- Copyright (c) 2026 Obtuse Networking LLC
     SPDX-License-Identifier: MIT -->
