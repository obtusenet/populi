#!/usr/bin/env bash
# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
# End to end: populi with a real scribe, as a site runs them.
#
#   scribe init -> populi init -> populi check -> populi serve
#     -> the editor's levels and texts -> the pages' script
#     -> scribe publishes, through populi's hooks: an unknown level is
#        refused, a known one is written to the members' directory
#
# It needs scribe: SCRIBE=/path/to/scribe, or scribe on the PATH, or
# ../scribe/bin/scribe (make build there).  Without one it says so and
# passes, since populi alone is tested by go test.
#
# Run with: make e2e
set -euo pipefail
cd "$(dirname "$0")/.."

BIN=${BIN:-bin/populi}
SCRIBE=${SCRIBE:-$(command -v scribe || echo ../scribe/bin/scribe)}
if [ ! -x "$SCRIBE" ]; then
	echo "e2e: skipped: no scribe (SCRIBE=/path/to/scribe)"
	exit 0
fi
PORT=${PORT:-18177}
MPORT=${MPORT:-18178}
ROOT=$(mktemp -d)
CONTENT=$ROOT/content
OUT=$ROOT/site-out
API="http://127.0.0.1:$PORT/api"
SVC="http://127.0.0.1:$MPORT/membership"
UH='X-Forwarded-User: e2e'
JH='Content-Type: application/json'

pass() { printf '  ok  %s\n' "$1"; }
fail() {
	printf 'FAIL  %s\n' "$1" >&2
	for l in serve populi; do
		[ -f "$ROOT/$l.log" ] || continue
		printf -- '--- %s said ---\n' "$l" >&2
		cat "$ROOT/$l.log" >&2
	done
	KEEP=1
	exit 1
}
cleanup() {
	for p in ${PID:-} ${MPID:-}; do kill "$p" 2>/dev/null || true; done
	if [ "${KEEP:-0}" = 1 ]; then
		printf 'the work is in %s\n' "$ROOT" >&2
	else
		rm -rf "$ROOT"
	fi
}
trap cleanup EXIT
wait_for() {
	for _ in $(seq 50); do
		curl -sf -o /dev/null "$@" && return 0
		sleep 0.1
	done
	return 1
}

echo "e2e: with $SCRIBE"

# --- the site, and the add-on -------------------------------------------------
"$SCRIBE" init "$CONTENT" >/dev/null
mkdir -p "$OUT"
"$BIN" init "$CONTENT" >/dev/null || fail "populi init"
[ -f "$CONTENT/addons/populi/addon.yaml" ] || fail "populi init wrote no addon.yaml"
! "$BIN" init "$CONTENT" >/dev/null 2>&1 || fail "populi init wrote over the add-on"
cat > "$CONTENT/addons/populi/membership.yaml" <<'YAML'
levels:
  - name: basic
    label: Basic
  - name: vip
    label: VIP
    includes: [basic]
YAML
git -C "$CONTENT" add addons
git -C "$CONTENT" -c user.name=e2e -c user.email=e2e@example.test commit -qm "the members' add-on" ||
	fail "committing the add-on"
pass "populi init writes the add-on, and nothing over it"

# --- populi's settings, check, serve ----------------------------------------
(umask 077 && echo sk_e2e > "$ROOT/signet.key")
cat > "$ROOT/populi.yaml" <<YAML
listen: "127.0.0.1:$MPORT"
content: $CONTENT
database: $ROOT/db/members.db
signet:
  validate_url: http://127.0.0.1:1/account/api/v1/validate
  api_key_file: $ROOT/signet.key
  cookie: member
YAML
"$BIN" check --config "$ROOT/populi.yaml" >"$ROOT/check.log" 2>&1 || { cat "$ROOT/check.log" >&2; fail "populi check"; }
pass "populi check"
"$BIN" serve --config "$ROOT/populi.yaml" >"$ROOT/populi.log" 2>&1 &
MPID=$!
wait_for "$SVC/api/levels" || fail "populi did not start"

levels=$(curl -sf "$SVC/api/levels")
[ "$levels" = '[{"name":"basic","label":"Basic"},{"name":"vip","label":"VIP","note":"includes Basic"}]' ] ||
	fail "the levels: $levels"
info=$(curl -sf -H "Origin: http://127.0.0.1:$MPORT" -H "$JH" -d '{"slug":"p","frontmatter":{"access":["basic"]}}' "$SVC/api/describe/access")
[ "$info" = '{"text":"Readable by the members of: Basic, VIP."}' ] || fail "the access text: $info"
code=$(curl -s -o /dev/null -w '%{http_code}' -H "Origin: https://evil.test" -H "$JH" -d '{}' "$SVC/api/describe/access")
[ "$code" = 403 ] || fail "a describe from another site: $code, want 403"
curl -sf "$SVC/members.js" | grep -q 'data-filled' || fail "the pages' script is not served"
pass "the editor's levels and texts, and the pages' script"

# --- scribe, with populi's hook ----------------------------------------------
mkdir -p "$CONTENT/hooks"
cp examples/hooks/populi-levels "$CONTENT/hooks/pre-publish"
chmod +x "$CONTENT/hooks/pre-publish"
POPULI_COMMAND=$PWD/$BIN POPULI_CONFIG=$ROOT/populi.yaml \
	"$SCRIBE" serve --content "$CONTENT" --out "$OUT" --listen "127.0.0.1:$PORT" >"$ROOT/serve.log" 2>&1 &
PID=$!
wait_for -H "$UH" "$API/pages" || fail "scribe did not start"

curl -sf -X POST -H "$UH" -H "$JH" -d '{"title":"For members"}' "$API/pages" >/dev/null || fail "creating a page"
etag=$(curl -sf -H "$UH" "$API/pages/for-members" | sed -n 's/.*"etag":"\([0-9a-f]*\)".*/\1/p')
save() {
	etag=$(curl -sf -X PUT -H "$UH" -H "$JH" -H "If-Match: $etag" \
		-d "{\"frontmatter\":{\"title\":\"For members\",\"access\":$1},\"body\":\"Members only.\\n\"}" \
		"$API/pages/for-members" | sed -n 's/.*"etag":"\([0-9a-f]*\)".*/\1/p')
	[ -n "$etag" ] || fail "saving with access $1"
}
save '["gold"]'
said=$(curl -s -w ' %{http_code}' -X POST -H "$UH" "$API/pages/for-members/publish")
case $said in *gold*" 422") ;; *) fail "an unknown level was not refused by the hook: $said" ;; esac
[ ! -e "$OUT/members/for-members.html" ] || fail "a refused page was written"
pass "populi's pre-publish hook refuses an unknown level"

save '["vip"]'
curl -sf -X POST -H "$UH" "$API/pages/for-members/publish" | grep -q '"published":true' || fail "publishing for vip"
[ -f "$OUT/members/for-members.html" ] || fail "the page is not in members/"
[ ! -f "$OUT/for-members.html" ] || fail "the page is on the public site"
grep -q 'For members: VIP' "$OUT/members/for-members.html" || fail "the page does not name its level"
grep -q 'src="/membership/members.js"' "$OUT/signin.html" || fail "the sign-in page does not load the script"
pass "a page for vip is built in members/, with the add-on's templates and pages"

echo "PASS: e2e"
