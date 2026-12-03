# The Debian package for populi

```
make distfile          # or scripts/predist.sh <version>
make pkg-debian        # VERSION=<v> for a test build
make debian-check      # the .deb under systemd, in a container
```

`scripts/pkg-debian.sh` builds the `.deb` for Debian 13 (amd64) in a
`debian:trixie` container, with Go 1.26 from trixie-backports and no
network, from the distfile, with this directory as `debian/`; lintian
checks it.  The image is the one scribe's build makes and is shared.
`scripts/debian-systemd-check.sh` installs it in a container with
systemd and checks the unit, the user, the configuration, and that
populi runs and answers.

The package runs populi as scribe's user, `_scribe`, made if scribe is
not installed; purging populi keeps the user and the member database
(`/var/lib/scribe/db`).  The unit, `populi.service`, is installed and
neither enabled nor started.

<!-- Copyright (c) 2026 Obtuse Networking LLC
     SPDX-License-Identifier: MIT -->
