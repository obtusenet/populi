#!/bin/sh
# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
#
# Check the members' web server examples (populi's *-levels) against a
# real scribe, signet and populi, on the system this runs on.  Each runs
# beside scribe's own example for the editor (Caddyfile, nginx.conf,
# httpd.conf), which is checked first, as scribe's check does.  Run as
# root, from a directory holding the binaries and the examples
# (scripts/web-servers-box.sh puts them there):
#
#   sh web-servers-check.sh <dir> [server ...]
#
# The servers are caddy, nginx and httpd (OpenBSD's); by default all
# three on OpenBSD and caddy and nginx elsewhere.  Each is a throwaway
# copy run from the shipped example, with only the paths, scribe's port
# and the password hashes put in, on the example's own ports (Caddy
# 8180 and 8181, nginx 8280 and 8281, httpd 8380 and 8381).  Each has
# its own scribe, run as nobody: over HTTP for Caddy, over FastCGI on a
# Unix socket for nginx and httpd.  Nothing in /etc is touched, and
# everything is stopped and removed at the end.  Checked for each:
#
#   - the editor needs the password, and answers with it;
#   - a page published through the editor is served from the site;
#   - the commit is by the user who logged in, even when the client
#     sends its own X-Forwarded-User (which httpd refuses outright);
#   - an uploaded SVG is sandboxed, also as .SVG, and uploads are nosniff.
#
# With signet and populi beside it (<dir>/signet, its web/ as
# <dir>/signet-web, and <dir>/populi; web-servers-box.sh builds
# them), the members' examples are checked as well: Caddyfile-levels
# (8182), nginx-levels.conf (8282) and httpd-levels.conf (8382), each
# with a real populi (over HTTP for Caddy and nginx, FastCGI for
# httpd) and the members' signet under /account (HTTP, and for httpd a
# second one over FastCGI on the same database).  The site gets the
# members' add-on, with two levels, basic and vip, which includes basic; a
# page of each is published through the editor, and three accounts
# sign in through the site, two of which sign up through the member
# API.  Checked:
#
#   - a public page and the subscribe page open with no session;
#   - a members page (in /members/) sends a visitor with no session to
#     the sign-in page, with the page as referrer, and shows nothing of
#     it;
#   - a basic member opens the basic page, and is sent to the subscribe
#     page from the vip one, whatever query they add;
#   - a signed-in account that is not a member is sent to the subscribe
#     page;
#   - a vip member opens both;
#   - /members/ goes to the front page, which lists the members' pages,
#     a page that is not there is 404, and the build's access file is
#     never served;
#   - the member API answers through the web server;
#   - a page published for basic mails its members (the sample
#     populi-mail hook, populi mail-publish, and a
#     sendmail that keeps the messages in a directory: nothing leaves),
#     each message with the RFC 8058 headers and a working unsubscribe
#     link;
#   - a members page's uploads are sandboxed and nosniff, and need the
#     level;
#   - with the member service down, and with signet down, no members
#     page opens.
set -eu
DIR=$(cd "${1:?usage: web-servers-check.sh <dir> [server ...]}" && pwd)
shift
OS=$(uname -s)
if [ $# -gt 0 ]; then SERVERS=$*
elif [ "$OS" = OpenBSD ]; then SERVERS="caddy nginx httpd"
else SERVERS="caddy nginx"
fi
[ "$(id -u)" = 0 ] || { echo "web-servers-check: run it as root" >&2; exit 1; }

case $OS in
OpenBSD) WWW=www;      NGINX_ETC=/etc/nginx ;;
FreeBSD) WWW=www;      NGINX_ETC=/usr/local/etc/nginx ;;
*)       WWW=www-data; NGINX_ETC=/etc/nginx ;;
esac
RUNAS=nobody
D=/var/www/scribe-check.$$
# OpenBSD's nginx and httpd chroot to /var/www: what they read while
# answering is named from inside it.
if [ "$OS" = OpenBSD ]; then C=${D#/var/www}; else C=$D; fi
PASS=check-$$
HTTP_PORT=18080
SIGNET_PORT=19090
MPASS=members-check-password-$$
SIGNET=
[ -x "$DIR/signet" ] && [ -d "$DIR/signet-web" ] && [ -x "$DIR/populi" ] && SIGNET=yes

fails=0
pids=
ok() { echo "  ok  $1"; }
no() { echo "  FAIL $1"; fails=$((fails + 1)); }
is() { if [ "$2" = "$3" ]; then ok "$1"; else no "$1 (got $2, want $3)"; fi; }
code() { curl -s -o /dev/null -w '%{http_code}' "$@" || true; }
as_user() {
	if [ "$OS" = FreeBSD ]; then SHELL=/bin/sh su -m "$RUNAS" -c "$1"
	else su -s /bin/sh "$RUNAS" -c "$1"
	fi
}
cleanup() {
	for p in $pids; do kill "$p" 2>/dev/null || true; done
	sleep 1
	rm -r "$D" 2>/dev/null || true
}
trap cleanup EXIT INT TERM

ports() {
	case $1 in caddy) echo "8180 8181" ;; nginx) echo "8280 8281" ;; httpd) echo "8380 8381" ;; esac
}
# levels_port server: the port of its members example.
levels_port() {
	case $1 in caddy) echo 8182 ;; nginx) echo 8282 ;; httpd) echo 8382 ;; esac
}
# members_listen server: where its populi listens.
members_listen() {
	case $1 in caddy) echo 127.0.0.1:19095 ;; nginx) echo 127.0.0.1:19096 ;; httpd) echo "$D/run/members-httpd.sock" ;; esac
}
for s in $SERVERS; do
	for p in $(ports "$s") ${SIGNET:+$(levels_port "$s")}; do
		[ "$(code "http://127.0.0.1:$p/")" = 000 ] ||
			{ echo "web-servers-check: port $p ($s) is in use" >&2; exit 1; }
	done
done

if [ -n "$SIGNET" ]; then
	for p in $SIGNET_PORT 19095 19096; do
		[ "$(code "http://127.0.0.1:$p/")" = 000 ] ||
			{ echo "web-servers-check: port $p (signet, populi) is in use" >&2; exit 1; }
	done
fi

mkdir -p "$D/conf" "$D/log" "$D/home"
install -d -o "$RUNAS" -g "$WWW" -m 2770 "$D/run"
chown "$RUNAS" "$D/home" "$D/log"
chmod 0755 "$D" "$D/conf"
cp "$DIR/scribe" "$D/scribe"
chmod 0755 "$D/scribe"

# wait_for url: until something answers it.
wait_for() {
	for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do
		[ "$(code "$1")" != 000 ] && return 0
		sleep 0.5
	done
	return 1
}

# scribe_for server listen: a site and the scribe instance that edits it.
scribe_for() {
	install -d -o "$RUNAS" -m 0755 "$D/$1"
	as_user "HOME=$D/home $D/scribe init $D/$1/content" >/dev/null
	cat > "$D/conf/scribe-$1.yaml" <<EOF
listen: $2
content: $D/$1/content
out: $D/$1/site-out
EOF
	as_user "cd $D/home && HOME=$D/home exec $D/scribe serve --config $D/conf/scribe-$1.yaml >>$D/log/scribe-$1.log 2>&1 & echo \$! > $D/home/scribe-$1.pid"
	pids="$pids $(cat "$D/home/scribe-$1.pid")"
}

# htpasswd_apr1 file: the user alice, in the form nginx reads.
htpasswd_apr1() {
	printf 'alice:%s\n' "$(openssl passwd -apr1 "$PASS")" > "$1"
	chown "root:$WWW" "$1"
	chmod 0640 "$1"
}

start_caddy() {
	scribe_for caddy "127.0.0.1:$HTTP_PORT"
	hash=$(caddy hash-password --plaintext "$PASS")
	{
		printf '{\n\tadmin off\n}\n'
		sed -e "s|/var/www/scribe/site-out|$D/caddy/site-out|" \
		    -e "s|/var/log/caddy/|$D/log/caddy-|" \
		    -e "s|127.0.0.1:8080|127.0.0.1:$HTTP_PORT|" \
		    -e "s|^		alice .*|		alice $hash|" \
		    "$DIR/Caddyfile"
	} > "$D/conf/Caddyfile"
	chown "$RUNAS" "$D/conf/Caddyfile"
	as_user "cd $D/home && HOME=$D/home XDG_DATA_HOME=$D/home XDG_CONFIG_HOME=$D/home exec caddy run --adapter caddyfile --config $D/conf/Caddyfile >>$D/log/caddy.log 2>&1 & echo \$! > $D/home/caddy.pid"
	pids="$pids $(cat "$D/home/caddy.pid")"
	[ -n "$SIGNET" ] || return 0
	{
		printf '{\n\tadmin off\n}\n'
		sed -e "s|/var/www/scribe/site-out|$D/caddy/site-out|" \
		    -e "s|/var/log/caddy/|$D/log/caddy-|" \
		    -e "s|127.0.0.1:9091|127.0.0.1:$SIGNET_PORT|g" \
		    -e "s|127.0.0.1:9095|$(members_listen caddy)|g" \
		    "$DIR/Caddyfile-levels"
	} > "$D/conf/Caddyfile-levels"
	chown "$RUNAS" "$D/conf/Caddyfile-levels"
	as_user "cd $D/home && HOME=$D/home XDG_DATA_HOME=$D/home XDG_CONFIG_HOME=$D/home exec caddy run --adapter caddyfile --config $D/conf/Caddyfile-levels >>$D/log/caddy-levels.log 2>&1 & echo \$! > $D/home/caddy-levels.pid"
	pids="$pids $(cat "$D/home/caddy-levels.pid")"
}

start_nginx() {
	scribe_for nginx "$D/run/nginx.sock"
	cp "$NGINX_ETC/fastcgi_params" "$NGINX_ETC/mime.types" "$D/conf/"
	install -d -m 0755 "$D/conf/nginx"
	htpasswd_apr1 "$D/conf/nginx/scribe.htpasswd"
	sed -e "s|unix:/run/scribe/fcgi.sock|unix:$C/run/nginx.sock|" \
	    -e "s|root /scribe/site-out;|root $C/nginx/site-out;|" \
	    -e "s|/etc/nginx/scribe.htpasswd|$C/conf/nginx/scribe.htpasswd|" \
	    "$DIR/nginx.conf" > "$D/conf/nginx-scribe.conf"
	if [ -n "$SIGNET" ]; then
		sed -e "s|root /scribe/site-out;|root $C/nginx/site-out;|" \
		    -e "s|127.0.0.1:9091|127.0.0.1:$SIGNET_PORT|" \
		    -e "s|127.0.0.1:9095|$(members_listen nginx)|" \
		    "$DIR/nginx-levels.conf" >> "$D/conf/nginx-scribe.conf"
	fi
	cat > "$D/conf/nginx.conf" <<EOF
user $WWW;
worker_processes 1;
pid $D/log/nginx.pid;
error_log $D/log/nginx-error.log;
events { worker_connections 64; }
http {
	include mime.types;
	access_log $D/log/nginx-access.log;
	include nginx-scribe.conf;
}
EOF
	nginx -t -q -c "$D/conf/nginx.conf" || { no "nginx -t accepts the example"; return 1; }
	nginx -c "$D/conf/nginx.conf"
	sleep 1
	pids="$pids $(cat "$D/log/nginx.pid")"
}

start_httpd() {
	scribe_for httpd "$D/run/httpd.sock"
	printf 'alice:%s\n' "$PASS" | htpasswd -I "$D/conf/httpd.htpasswd" >/dev/null
	chown "root:$WWW" "$D/conf/httpd.htpasswd"
	chmod 0640 "$D/conf/httpd.htpasswd"
	{
		echo "prefork 1"
		sed -e "s|root \"/scribe/site-out\"|root \"$C/httpd/site-out\"|" \
		    -e "s|\"/run/scribe/fcgi.sock\"|\"$C/run/httpd.sock\"|" \
		    -e "s|\"/conf/scribe.htpasswd\"|\"$C/conf/httpd.htpasswd\"|" \
		    "$DIR/httpd.conf"
		if [ -n "$SIGNET" ]; then
			sed -e "s|root \"/scribe/site-out\"|root \"$C/httpd/site-out\"|" \
			    -e "s|\"/run/scribe/members.sock\"|\"$C/run/members-httpd.sock\"|" \
			    -e "s|\"/run/signet-members/fcgi.sock\"|\"$C/run/signet.sock\"|" \
			    "$DIR/httpd-levels.conf"
		fi
	} > "$D/conf/httpd.conf"
	httpd -n -f "$D/conf/httpd.conf" >/dev/null 2>&1 || { no "httpd -n accepts the example"; return 1; }
	httpd -d -f "$D/conf/httpd.conf" >>"$D/log/httpd.log" 2>&1 &
	pids="$pids $!"
}

# start_signet: the members' signet under /account, with three
# accounts (basic@, vip@, stranger@) and an API client for
# populi; over HTTP, and a second over FastCGI on the same
# database for httpd.
start_signet() {
	install -d -o "$RUNAS" -m 0700 "$D/signet"
	cp "$DIR/signet" "$D/signet-bin"
	cp -R "$DIR/signet-web" "$D/signet-web"
	chmod -R a+rX "$D/signet-bin" "$D/signet-web"
	secret=$(openssl rand -hex 32)
	for kind in http fcgi; do
		if [ $kind = http ]; then
			listen="127.0.0.1:$SIGNET_PORT" protocol=http
		else
			listen="$D/run/signet.sock" protocol=fastcgi
		fi
		cat > "$D/conf/signet-$kind.yaml" <<CONF
listen: "$listen"
protocol: "$protocol"
socket_mode: "0660"
base_path: "/account"
database_path: "$D/signet/sessions.db"
csv_path: "$D/signet/users.csv"
templates_dir: "$D/signet-web/templates"
static_dir: "$D/signet-web/static"
cookie_name: "member"
cookie_secret: "$secret"
cookie_secure: false
cookie_samesite: lax
log_syslog: false
auth_methods:
  password: "enabled"
mail:
  program: ""
trusted_proxies: ["127.0.0.1", "::1"]
CONF
		chown "$RUNAS" "$D/conf/signet-$kind.yaml"
		chmod 0600 "$D/conf/signet-$kind.yaml"
	done
	install -o "$RUNAS" -m 0644 /dev/null "$D/log/signet.log"
	for m in basic vip stranger; do
		as_user "HOME=$D/home $D/signet-bin user-add -config $D/conf/signet-http.yaml $m@example.com '$MPASS'" >>"$D/log/signet.log" 2>&1 ||
			{ no "signet user-add $m"; return 1; }
	done
	key=$(as_user "HOME=$D/home $D/signet-bin client-add -config $D/conf/signet-http.yaml populi" 2>>"$D/log/signet.log" |
		sed -n 's/.*\(sk_[A-Za-z0-9_-]*\).*/\1/p')
	[ -n "$key" ] || { no "signet client-add populi"; return 1; }
	printf '%s\n' "$key" > "$D/conf/members.key"
	chown "$RUNAS" "$D/conf/members.key"
	chmod 0600 "$D/conf/members.key"
	for kind in http fcgi; do
		as_user "cd $D/home && HOME=$D/home exec $D/signet-bin serve -config $D/conf/signet-$kind.yaml >>$D/log/signet.log 2>&1 & echo \$! > $D/home/signet-$kind.pid"
		pids="$pids $(cat "$D/home/signet-$kind.pid")"
	done
	wait_for "http://127.0.0.1:$SIGNET_PORT/account/login" || { no "signet answers"; return 1; }
	# A sendmail that keeps each message in $D/mail, named for its
	# recipient: nothing leaves the machine.
	install -d -o "$RUNAS" -m 0755 "$D/mail"
	cat > "$D/conf/sendmail" <<SENDMAIL
#!/bin/sh
for a; do to=\$a; done
cat > "$D/mail/\$to"
SENDMAIL
	chmod 0755 "$D/conf/sendmail"
	cp "$DIR/populi" "$D/populi"
	chmod 0755 "$D/populi"
}

# start_members server: the member service of that server's site, run
# as scribe's user, and the sample mail hook in its content.
start_members() {
	cat > "$D/conf/members-$1.yaml" <<CONF
listen: $(members_listen "$1")
content: $D/$1/content
out: $D/$1/site-out
database: $D/$1/db/members.db
signet:
  validate_url: http://127.0.0.1:$SIGNET_PORT/account/api/v1/validate
  api_key_file: $D/conf/members.key
  cookie: member
  cache: 0s
mail:
  from: News <news@example.com>
  sendmail: $D/conf/sendmail
CONF
	chown "$RUNAS" "$D/conf/members-$1.yaml"
	as_user "cd $D/home && HOME=$D/home exec $D/populi serve --config $D/conf/members-$1.yaml >>$D/log/members-$1.log 2>&1 & echo \$! > $D/home/members-$1.pid"
	pids="$pids $(cat "$D/home/members-$1.pid")"
	cp "$DIR/populi-mail" "$D/conf/populi-mail"
	chmod 0755 "$D/conf/populi-mail"
	install -d -o "$RUNAS" -m 0755 "$D/$1/content/hooks"
	cat > "$D/$1/content/hooks/post-publish" <<HOOK
#!/bin/sh
POPULI_COMMAND=$D/populi POPULI_CONFIG=$D/conf/members-$1.yaml exec sh $D/conf/populi-mail
HOOK
	chown "$RUNAS" "$D/$1/content/hooks/post-publish"
	chmod 0755 "$D/$1/content/hooks/post-publish"
	sleep 1
}

check() {
	s=$1
	set -- $(ports "$s")
	site=http://127.0.0.1:$1 editor=http://127.0.0.1:$2
	echo "--- $s ($OS): site $1, editor $2"
	if ! wait_for "$editor/" || ! wait_for "$site/"; then
		no "$s answers"
		tail -n 5 "$D"/log/*"$s"* 2>/dev/null || true
		return
	fi
	for i in 1 2 3 4 5 6 7 8 9 10; do
		[ "$(code -u "alice:$PASS" "$editor/api/pages")" = 200 ] && break
		sleep 0.5
	done
	is "the editor needs the password" "$(code "$editor/api/pages")" 401
	# httpd turns the header away before it asks for the password.
	want=401
	[ "$s" = httpd ] && want=400
	is "a client's X-Forwarded-User does not get in" \
		"$(code -H 'X-Forwarded-User: alice' "$editor/api/pages")" "$want"
	is "the editor answers with the password" "$(code -u "alice:$PASS" "$editor/api/pages")" 200

	forged=$(code -u "alice:$PASS" -H 'X-Forwarded-User: mallory' "$editor/api/pages")
	if [ "$s" = httpd ]; then
		is "httpd refuses a client's X-Forwarded-User" "$forged" 400
	else
		is "a client's X-Forwarded-User is not the user" "$forged" 200
	fi
	curl -s -o /dev/null -u "alice:$PASS" -H 'X-Forwarded-User: mallory' \
		-X POST -H 'Content-Type: application/json' "$editor/api/pages/hello/publish" || true
	if [ "$s" = httpd ]; then
		curl -s -o /dev/null -u "alice:$PASS" -X POST -H 'Content-Type: application/json' \
			"$editor/api/pages/hello/publish" || true
	fi
	author=$(git -c safe.directory='*' -C "$D/$s/content" log -1 --format=%an)
	is "the publish is committed as the user who logged in" "$author" alice
	is "the site serves the published page" "$(code "$site/hello.html")" 200

	install -d -m 0755 "$D/$s/site-out/assets/hello"
	echo '<svg xmlns="http://www.w3.org/2000/svg"/>' > "$D/$s/site-out/assets/hello/x.svg"
	cp "$D/$s/site-out/assets/hello/x.svg" "$D/$s/site-out/assets/hello/Y.SVG"
	echo png > "$D/$s/site-out/assets/hello/z.png"
	chmod 0644 "$D/$s/site-out/assets/hello/"*
	# scribe's, like the rest of the site: the next build swaps it out.
	chown -R "$RUNAS" "$D/$s/site-out/assets"
	for f in x.svg Y.SVG; do
		hdr=$(curl -sI "$site/assets/hello/$f" | tr -d '\r')
		case $hdr in
		*"Content-Security-Policy: sandbox;"*) ok "an uploaded $f is sandboxed" ;;
		*) no "an uploaded $f is sandboxed" ;;
		esac
	done
	hdr=$(curl -sI "$site/assets/hello/z.png" | tr -d '\r')
	case $hdr in
	*"X-Content-Type-Options: nosniff"*) ok "an upload is nosniff" ;;
	*) no "an upload is nosniff" ;;
	esac
}

# publish slug title level: a page for that level, through the editor.
# publish SLUG TITLE LEVEL: a page for LEVEL, or a public one for "public".
publish() {
	access=",\"access\":[\"$3\"]"
	[ "$3" = public ] && access=
	etag=$(curl -s -u "alice:$PASS" -H 'Content-Type: application/json' \
		-d "{\"title\":\"$2\"}" "$editor/api/pages" | sed -n 's/.*"etag":"\([0-9a-f]*\)".*/\1/p')
	is "the $3 page $1 is saved" "$(code -u "alice:$PASS" -X PUT \
		-H 'Content-Type: application/json' -H "If-Match: $etag" \
		-d "{\"frontmatter\":{\"title\":\"$2\"$access},\"body\":\"MEMBERS-$1\\n\"}" \
		"$editor/api/pages/$1")" 200
	answer=$(curl -s -u "alice:$PASS" -X POST -H 'Content-Type: application/json' "$editor/api/pages/$1/publish" || true)
	case $answer in
	*'"published":true'*warning*|*warning*'"published":true'*) no "the $3 page $1 is published: $answer" ;;
	*'"published":true'*) ok "the $3 page $1 is published" ;;
	*) no "the $3 page $1 is published: $answer" ;;
	esac
	dir=members/
	[ "$3" = public ] && dir=
	if [ -f "$D/$s/site-out/$dir$1.html" ]; then ok "and built into ${dir:-the site's root}"
	else no "and built into ${dir:-the site's root} ($(cd "$D/$s/site-out" && find . -name '*.html' | tr '\n' ' '))"
	fi
}

# signin jar account: a session of the members' signet, through the site.
signin() {
	rm -f "$1"
	curl -s -o /dev/null -c "$1" -H "Origin: $members" \
		--data-urlencode "email=$2@example.com" --data-urlencode "password=$MPASS" "$members/account/login" || true
}
# signup jar level: the account of the session becomes a member, mail on.
signup() {
	curl -s -b "$1" -H "Origin: $members" -H 'Content-Type: application/json' \
		-d "{\"name\":\"Member\",\"level\":\"$2\",\"mail\":true}" "$members/membership/api/signup" || true
}
location() { curl -s -o /dev/null -w '%{redirect_url}' "$@" || true; }
body() { curl -s "$@" || true; }

levels_check() {
	s=$1
	members=http://127.0.0.1:$(levels_port "$s")
	set -- $(ports "$s")
	editor=http://127.0.0.1:$2
	echo "--- $s levels ($OS): site ${members##*:}"
	# The members' add-on's pages, public, before the add-on is there.
	publish signin Signin public
	publish signout Signout public
	publish account Account public
	publish subscribe Subscribe public
	mkdir -p "$D/$s/content/addons/populi"
	cat > "$D/$s/content/addons/populi/addon.yaml" <<YAML
contract: 1
restricted: {dir: members}
pages:
  - {role: signin, slug: signin}
  - {role: signout, slug: signout}
  - {role: manage, slug: account}
  - {role: subscribe, slug: subscribe}
data: membership.yaml
YAML
	cat > "$D/$s/content/addons/populi/membership.yaml" <<YAML
levels:
  - name: basic
  - name: vip
    includes: [basic]
mail:
  types: [page]
YAML
	chown -R "$RUNAS" "$D/$s/content/addons" 2>/dev/null || true
	start_members "$s"
	publish club Club basic
	publish gold Gold vip
	wait_for "$members/" || { no "$s levels answers"; return; }

	is "a public page opens with no session" "$(code "$members/hello.html")" 200
	is "the subscribe page opens with no session" "$(code "$members/subscribe.html")" 200
	is "a members page with no session sends to sign in" "$(code "$members/members/club.html")" 302
	case $(location "$members/members/club.html") in
	*/signin.html\?referrer=*club.html*) ok "to the sign-in page, to come back" ;;
	*) no "to the sign-in page, to come back (got $(location "$members/members/club.html"))" ;;
	esac
	case $(body "$members/members/club.html") in
	*MEMBERS-club*) no "a visitor with no session sees nothing of the page" ;;
	*) ok "a visitor with no session sees nothing of the page" ;;
	esac

	jar=$D/home/jar-$s-stranger
	signin "$jar" stranger
	case $(location -b "$jar" "$members/members/club.html") in
	*/subscribe.html*) ok "a signed-in account that is no member is sent to the subscribe page" ;;
	*) no "a signed-in account that is no member is sent to the subscribe page (got $(location -b "$jar" "$members/members/club.html"))" ;;
	esac

	jar=$D/home/jar-$s-vip
	signin "$jar" vip
	case $(signup "$jar" vip) in
	*'"ok":true'*) ok "vip@ becomes a member through the web server" ;;
	*) no "vip@ becomes a member through the web server: $(signup "$jar" vip)" ;;
	esac
	jar=$D/home/jar-$s-basic
	signin "$jar" basic
	signup "$jar" basic >/dev/null
	case $(body -b "$jar" "$members/membership/api/me") in
	*'"level":"basic"'*) ok "the member API answers through the web server" ;;
	*) no "the member API answers through the web server: $(body -b "$jar" "$members/membership/api/me")" ;;
	esac
	is "a basic member opens the basic page" "$(code -b "$jar" "$members/members/club.html")" 200
	case $(body -b "$jar" "$members/members/club.html") in
	*MEMBERS-club*) ok "and reads the page" ;;
	*) no "and reads the page" ;;
	esac
	is "a basic member is sent on from the vip page" "$(code -b "$jar" "$members/members/gold.html")" 302
	case $(location -b "$jar" "$members/members/gold.html") in
	*/subscribe.html*) ok "to the subscribe page" ;;
	*) no "to the subscribe page (got $(location -b "$jar" "$members/members/gold.html"))" ;;
	esac
	is "the visitor's query cannot choose the check" \
		"$(code -b "$jar" "$members/members/gold.html?X-Forwarded-Uri=/members/club.html")" 302
	is "nor a header of the visitor's" \
		"$(code -b "$jar" -H 'X-Forwarded-Uri: /members/club.html' "$members/members/gold.html")" 302

	# Mail on publish: a page for basic goes to basic@ and vip@.
	rm -f "$D/mail/"*
	publish news News basic
	for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do
		[ -f "$D/mail/vip@example.com" ] && [ -f "$D/mail/basic@example.com" ] && break
		sleep 0.5
	done
	if [ -f "$D/mail/basic@example.com" ] && [ -f "$D/mail/vip@example.com" ]; then
		ok "a page for basic is mailed to the members of basic and vip"
	else
		no "a page for basic is mailed to the members of basic and vip (mailed: $(ls "$D/mail" | tr '\n' ' '))"
	fi
	msg=$(tr -d '\r' < "$D/mail/basic@example.com" 2>/dev/null || true)
	case $msg in
	*"List-Unsubscribe-Post: List-Unsubscribe=One-Click"*"/members/news.html"*) ok "with the one-click headers and the page's address" ;;
	*) no "with the one-click headers and the page's address: $msg" ;;
	esac
	unsub=$(printf '%s\n' "$msg" | sed -n 's/^List-Unsubscribe: <[a-z]*:\/\/[^/]*\(\/.*\)>$/\1/p')
	case $(body "$members$unsub") in
	*"Stop the mail"*) ok "its unsubscribe link opens through the web server" ;;
	*) no "its unsubscribe link opens through the web server ($unsub)" ;;
	esac

	jar=$D/home/jar-$s-vip
	is "a vip member opens the vip page" "$(code -b "$jar" "$members/members/gold.html")" 200
	is "a vip member opens the basic page, which vip includes" "$(code -b "$jar" "$members/members/club.html")" 200
	is "/members/ goes to the front page" "$(code -b "$jar" "$members/members/")" 302
	case $(location -b "$jar" "$members/members/") in
	*://*/|/) ok "to /" ;;
	*) no "to / (got $(location -b "$jar" "$members/members/"))" ;;
	esac
	is "a members page that is not there" "$(code -b "$jar" "$members/members/nothing.html")" 404
	case $(body -b "$jar" "$members/members/.access.json") in
	*'"club"'*) no "the build's access file is served" ;;
	*) ok "the build's access file is not served" ;;
	esac
	case $(body "$members/") in
	*/members/club.html*) ok "the front page lists the members page" ;;
	*) no "the front page lists the members page" ;;
	esac

	install -d -m 0755 "$D/$s/site-out/members/assets/club"
	echo '<svg xmlns="http://www.w3.org/2000/svg"/>' > "$D/$s/site-out/members/assets/club/x.svg"
	echo png > "$D/$s/site-out/members/assets/club/z.png"
	chmod 0644 "$D/$s/site-out/members/assets/club/"*
	chown -R "$RUNAS" "$D/$s/site-out/members/assets"
	hdr=$(curl -sI -b "$jar" "$members/members/assets/club/x.svg" | tr -d '\r')
	case $hdr in
	*" 200"*"Content-Security-Policy: sandbox;"*) ok "a members page's SVG upload is sandboxed" ;;
	*) no "a members page's SVG upload is sandboxed" ;;
	esac
	hdr=$(curl -sI -b "$jar" "$members/members/assets/club/z.png" | tr -d '\r')
	case $hdr in
	*" 200"*"X-Content-Type-Options: nosniff"*) ok "a members page's upload is nosniff" ;;
	*) no "a members page's upload is nosniff" ;;
	esac
	is "a members page's upload needs the level too" "$(code "$members/members/assets/club/z.png")" 302

	# The member service down: nothing of the levels opens.
	kill "$(cat "$D/home/members-$s.pid")" 2>/dev/null || true
	sleep 1
	case $(body -b "$jar" "$members/members/club.html") in
	*MEMBERS-club*) no "with the member service down, a members page opens" ;;
	*) ok "with the member service down, no members page opens" ;;
	esac
	start_members "$s" >/dev/null
	wait_for "$members/" || true
	is "and with it back, it opens again" "$(code -b "$jar" "$members/members/club.html")" 200
}

if [ -n "$SIGNET" ]; then
	start_signet || SIGNET=
fi
[ -n "$SIGNET" ] || echo "web-servers-check: levels skipped: no signet or populi in $DIR"

for s in $SERVERS; do
	command -v "$s" >/dev/null || { no "$s is installed"; continue; }
	"start_$s" || continue
	check "$s"
	if [ -n "$SIGNET" ] && [ -n "$(levels_port "$s")" ]; then
		levels_check "$s"
	fi
done

# Last: with signet down, no members page opens.
if [ -n "$SIGNET" ]; then
	kill "$(cat "$D/home/signet-http.pid")" "$(cat "$D/home/signet-fcgi.pid")" 2>/dev/null || true
	sleep 1
	for s in $SERVERS; do
		p=$(levels_port "$s")
		[ -n "$p" ] || continue
		case $(curl -s -b "$D/home/jar-$s-vip" "http://127.0.0.1:$p/members/club.html" || true) in
		*MEMBERS-club*) no "$s: with signet down, a members page opens" ;;
		*) ok "$s: with signet down, no members page opens" ;;
		esac
	done
fi

if [ "$fails" = 0 ]; then
	echo "web-servers-check ($OS: $SERVERS): ok"
else
	echo "web-servers-check ($OS: $SERVERS): $fails failures"
	for f in "$D"/log/*.log; do echo "== $f"; tail -n 8 "$f"; done
	exit 1
fi
