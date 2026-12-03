# The OpenBSD port for populi

This directory is an OpenBSD ports-tree port for populi, the member
service of a scribe site.  It is built for OpenBSD 7.9 and 8.0 from the
same files, as scribe's port is, and the same way: from the release's
tarball, with the Go modules (SQLite's C sources among them) vendored,
so it builds without network access.

```
make distfile
make pkg-openbsd OBSDBOX=user@host       # an OpenBSD 7.9 or 8.0 box
```

`scripts/pkg-openbsd.sh` copies the tarball and this directory to the
box (`/usr/ports/www/populi`), builds the package there with the tests,
runs `port-lib-depends-check`, and brings the package back to
`dist/openbsd-<release>/`.  A test of unreleased work:

```
./scripts/predist.sh 0.1.0beta1
make pkg-openbsd OBSDBOX=user@host VERSION=0.1.0beta1
```

## The user

populi runs as scribe's user, `_scribe` (uid and gid 620), which reads
the content repository and the built site.  The package declares it
with the same `@newuser` and `@newgroup` lines as scribe's, so either
package may be installed first, and its `pre-fake` target adds the
user's line to the ports tree's `user.list` when it is missing, as
scribe's does.

## What gets installed

```
/usr/local/sbin/populi                  the member service
/etc/rc.d/populi                        the rc script (pkg/populi.rc)
/etc/populi/populi.yaml                 the configuration, from the sample;
                                        root:_scribe 0640, kept when edited
/usr/local/man/man{7,8}/populi.*        the manual pages
/usr/local/share/doc/populi/            README.md, DESIGN.md, LICENSE,
                                        THIRD-PARTY-NOTICES, sbom.spdx.json
/usr/local/share/doc/pkg-readmes/populi what to do after installing
/usr/local/share/examples/populi/       hooks, web servers, signet, mail, apps
```

## Changing the package

The file list is `pkg/PLIST`.  When the installed files change, run
`make update-plist` on the box and copy the result back.

<!-- Copyright (c) 2026 Obtuse Networking LLC
     SPDX-License-Identifier: MIT -->
