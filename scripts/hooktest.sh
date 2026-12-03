#!/bin/sh
# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
# Tests the hooks in examples/hooks as scribe runs them (scribe-hooks(8)):
# with the SCRIBE_* environment, and a populi that says how it was run.
set -u
cd "$(dirname "$0")/.."
M=$PWD/examples/hooks
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
fail=0
no() { echo "FAIL: $*"; fail=1; }
mkdir -p "$T/bin"
cd "$T"
export SCRIBE_SLUG=p SCRIBE_USER=alice SCRIBE_ROLE=publisher SCRIBE_CONTENT=$T
cat > "$T/bin/fake-members" <<FAKE
#!/bin/sh
echo "\$* \$SCRIBE_SLUG \${SCRIBE_ACCESS:-}" > "$T/members.ran"
[ "\${SCRIBE_ACCESS:-}" != nope ] || { echo "access names nope"; exit 1; }
FAKE
chmod +x "$T/bin/fake-members"
rm -f "$T/members.ran"
SCRIBE_EVENT=pre-publish POPULI_COMMAND="$T/bin/fake-members" sh "$M/populi-levels" || no "populi-levels: a public page refused"
[ ! -f "$T/members.ran" ] || no "populi-levels: asked for a public page"
SCRIBE_EVENT=pre-publish SCRIBE_ACCESS="basic vip" POPULI_COMMAND="$T/bin/fake-members" POPULI_CONFIG=/etc/populi/p.yaml \
	sh "$M/populi-levels" || no "populi-levels: refused basic vip"
[ "$(cat "$T/members.ran" 2>/dev/null)" = "hook pre-publish --config /etc/populi/p.yaml p basic vip" ] ||
	no "populi-levels ran: $(cat "$T/members.ran" 2>/dev/null)"
out=$(SCRIBE_EVENT=pre-publish SCRIBE_ACCESS=nope POPULI_COMMAND="$T/bin/fake-members" sh "$M/populi-levels") &&
	no "populi-levels: did not refuse"
[ "$out" = "access names nope" ] || no "populi-levels said: $out"
rm -f "$T/members.ran"
SCRIBE_EVENT=post-publish SCRIBE_WAS=draft SCRIBE_ACCESS=basic POPULI_COMMAND="$T/bin/fake-members" \
	POPULI_CONFIG=/etc/populi/p.yaml PATH=$T/bin:$PATH sh "$M/populi-mail" >/dev/null || no "populi-mail failed"
i=0; while [ $i -lt 20 ] && [ ! -f "$T/members.ran" ]; do sleep 0.1; i=$((i+1)); done
[ "$(cat "$T/members.ran" 2>/dev/null)" = "mail-publish --config /etc/populi/p.yaml p basic" ] ||
	no "populi-mail ran: $(cat "$T/members.ran" 2>/dev/null)"
rm -f "$T/members.ran"
SCRIBE_EVENT=post-publish SCRIBE_WAS=published POPULI_COMMAND="$T/bin/fake-members" PATH=$T/bin:$PATH sh "$M/populi-mail" >/dev/null
sleep 0.3
[ ! -f "$T/members.ran" ] || no "populi-mail mailed a republish"

[ $fail = 0 ] && echo "hooktest: ok"
exit $fail
