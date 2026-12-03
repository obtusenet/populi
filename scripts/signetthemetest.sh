#!/bin/sh
# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
# Tests examples/signet/signet-theme.sh on templates shaped like signet's:
# a login page without <main>, an account page with one, mail templates.
# With SIGNET_SRC set to a signet checkout, its own templates are themed
# as well, and checked the same way.
set -u
cd "$(dirname "$0")/.."
SCRIPT=examples/signet/signet-theme.sh
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
fail=0
no() { echo "signetthemetest: FAIL $*"; fail=1; }

mkdir -p "$T/src/email"
cat > "$T/src/login.html" <<'EOF'
<!DOCTYPE html>
<html>
<head>
  <title>Signet - Login</title>
  <style>
    :root { --bg: #fff; }
  </style>
</head>
<body>
  <div class="container">
    <h1>🔐 Signet Login</h1>
    <form method="post"></form>
  </div>
</body>
</html>
EOF
cat > "$T/src/account.html" <<'EOF'
<!DOCTYPE html>
<html>
<head>
  <title>Signet - Your Account</title>
  <style>
  </style>
</head>
<body>
  <main>
    <h1>Your account</h1>
  </main>
</body>
</html>
EOF
echo "Hello {{.Email}}" > "$T/src/email/recover.txt"
printf ':root { --primary: #123456; }\n' > "$T/style.css"

# check FILE: one skip link, one header, one <main id="main"> closed once.
check() {
	f=$1
	[ "$(grep -c 'class="skip" href="#main"' "$f")" = 1 ] || no "$f: the skip link"
	grep -q '<header class="site-head"><a href="/">Tom &amp; &lt;Jerry&gt;</a></header>' "$f" || no "$f: the header, with the name escaped"
	[ "$(grep -c '<main id="main">' "$f")" = 1 ] || no "$f: <main id=\"main\">"
	[ "$(grep -c '</main>' "$f")" = 1 ] || no "$f: </main>"
	grep -q -- '--primary: #123456' "$f" || no "$f: the site's style"
}

sh "$SCRIPT" "$T/src" "$T/out" 'Tom & <Jerry>' "$T/style.css" >/dev/null || no "the script failed"
check "$T/out/login.html"
check "$T/out/account.html"
grep -q '<title>Sign in - Tom &amp; &lt;Jerry&gt;</title>' "$T/out/login.html" || no "the login page's title"
grep -q '<h1>Sign in to Tom &amp; &lt;Jerry&gt;</h1>' "$T/out/login.html" || no "the login page's heading"
grep -q '<title>Your Account - Tom &amp; &lt;Jerry&gt;</title>' "$T/out/account.html" || no "the account page's title"
grep -q '<form method="post"></form>' "$T/out/login.html" || no "the login page lost its form"
cmp -s "$T/src/email/recover.txt" "$T/out/email/recover.txt" || no "a mail template changed"

# Again over its own output: replaced, not doubled.
sh "$SCRIPT" "$T/src" "$T/out" 'Tom & <Jerry>' "$T/style.css" >/dev/null || no "a second run failed"
check "$T/out/login.html"
# A directory it did not make is left alone.
mkdir "$T/other"
echo keep > "$T/other/keep"
if sh "$SCRIPT" "$T/src" "$T/other" 'X' >/dev/null 2>&1; then no "it replaced a directory it did not make"; fi
[ -f "$T/other/keep" ] || no "a directory it did not make lost a file"
# Not signet's templates: refused.
if sh "$SCRIPT" "$T/other" "$T/out2" 'X' >/dev/null 2>&1; then no "it took a directory without login.html"; fi

if [ -n "${SIGNET_SRC:-}" ] && [ -d "$SIGNET_SRC/web/templates" ]; then
	sh "$SCRIPT" "$SIGNET_SRC/web/templates" "$T/real" 'Tom & <Jerry>' "$T/style.css" >/dev/null || no "signet's own templates"
	for f in "$T"/real/*.html; do check "$f"; done
fi

[ "$fail" = 0 ] && echo "signetthemetest: ok"
exit "$fail"
