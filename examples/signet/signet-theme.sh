#!/bin/sh
# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
#
# signet-theme.sh: the members' signet's pages, in the site's name and
# colours (populi-setup(7)).
#
#   sh signet-theme.sh SRC DST NAME [STYLE]
#
# SRC is the installed signet's own templates (on OpenBSD
# /usr/local/share/examples/signet/web/templates), so the pages always
# match that signet's forms and scripts.  DST is written new, for the
# members' signet's templates_dir; it is replaced only when an earlier
# run of this script made it.  NAME is the site's name.  STYLE, when
# given, is a CSS file added to each page's own styles: signet's pages
# take their colours from custom properties (--bg, --surface, --text,
# --primary, ...; signet-template(5), APPEARANCE), so a :root { ... }
# with the site's is usually all it needs, and its fonts.
#
# Each page keeps its markup and script, and gets:
#   - the title "<page> - NAME", and on the login page the heading
#     "Sign in to NAME";
#   - a skip link, and a header with NAME linking back to the site;
#   - a <main id="main"> landmark.
# The mail templates are copied as they are.  Run it again after
# upgrading signet.
#
# POSIX sh, sed and awk.
set -eu
src=${1:?usage: signet-theme.sh SRC DST NAME [STYLE]}
dst=${2:?usage: signet-theme.sh SRC DST NAME [STYLE]}
name=${3:?usage: signet-theme.sh SRC DST NAME [STYLE]}
style=${4:-}

[ -f "$src/login.html" ] || { echo "signet-theme.sh: $src has no login.html: not signet's templates" >&2; exit 1; }
[ -z "$style" ] || [ -r "$style" ] || { echo "signet-theme.sh: cannot read $style" >&2; exit 1; }
mark=.signet-theme
if [ -e "$dst" ]; then
	if [ ! -f "$dst/$mark" ]; then
		echo "signet-theme.sh: $dst is there and this script did not make it: give a new directory" >&2
		exit 1
	fi
	rm -rf "$dst"
fi
mkdir -p "$dst"
cp -R "$src/." "$dst/"
echo "made by signet-theme.sh from $src; it replaces this directory when run again" > "$dst/$mark"

# The name, as HTML text.
html=$(printf '%s' "$name" | sed 's/&/\&amp;/g; s/</\&lt;/g; s/>/\&gt;/g; s/"/\&quot;/g')

for f in "$dst"/*.html; do
	[ -f "$f" ] || continue
	awk -v name="$html" -v style="$style" -v hasmain="$(grep -c '<main' "$f" || true)" '
	function lit(s) { gsub(/[\\&]/, "\\\\&", s); return s }
	/<title>Signet - Login<\/title>/ { sub(/<title>Signet - Login<\/title>/, "<title>Sign in - " lit(name) "</title>") }
	/<title>Signet - / { sub(/<title>Signet - /, "<title>"); sub(/<\/title>/, " - " lit(name) "</title>") }
	/<h1>[^<]*Signet Login<\/h1>/ { sub(/<h1>[^<]*Signet Login<\/h1>/, "<h1>Sign in to " lit(name) "</h1>") }
	/<\/style>/ && !styled {
		styled = 1
		print "    /* The site (signet-theme.sh) */"
		print "    .skip { position: absolute; left: -9999px; top: 0; padding: 8px 16px; background: var(--surface, #fff); }"
		print "    .skip:focus { left: 8px; top: 8px; z-index: 10; }"
		print "    body { flex-direction: column; align-items: center; }"
		print "    .site-head { width: 100%; max-width: 480px; margin: 24px auto 0; padding: 0 16px; box-sizing: border-box; }"
		print "    .site-head a { font-weight: 700; font-size: 1.15rem; color: var(--heading, inherit); text-decoration: none; }"
		if (style != "") {
			while ((getline line < style) > 0) print "    " line
			close(style)
		}
	}
	/<body>/ && !bodied {
		bodied = 1
		print
		print "<a class=\"skip\" href=\"#main\">Skip to the content</a>"
		print "<header class=\"site-head\"><a href=\"/\">" name "</a></header>"
		if (!hasmain) { print "<main id=\"main\">"; wrapped = 1 }
		next
	}
	/<main>/ { sub(/<main>/, "<main id=\"main\">") }
	/<\/body>/ && wrapped { print "</main>" }
	{ print }
	' "$f" > "$f.new"
	mv "$f.new" "$f"
done
echo "signet-theme.sh: wrote $dst"
