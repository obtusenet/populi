#!/bin/sh
# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
#
# Install the Debian package in a debian:trixie container with systemd
# running, and check the unit:
#
#   ./scripts/debian-systemd-check.sh              # the release's .deb
#   ./scripts/debian-systemd-check.sh 0.1.0beta1   # a test build
#   ./scripts/debian-systemd-check.sh path/to/populi.deb
#
# The container is privileged, because systemd needs the cgroups, and
# it is removed at the end whatever happens.  Checked:
#
#   - the package installs; scribe's user, made if scribe is not there;
#     the configuration's owner and mode;
#   - the unit passes systemd-analyze verify, and is installed but
#     neither enabled nor started;
#   - with keys of its own, populi check reads the sample configuration;
#   - the service runs as _scribe, makes its database in
#     /var/lib/scribe/db (770), and answers, refusing all while the site
#     has no add-on; after populi init, it answers the levels;
#   - remove keeps the configuration; purge removes it, and keeps the
#     user and the database.
set -eu
cd "$(dirname "$0")/.."
case "${1:-}" in
*.deb)	DEB=$1 ;;
*)	V=${1:-$(sed -n 's/^var Version = "\(.*\)"$/\1/p' internal/version/version.go)}
	DV=$(printf '%s' "$V" | sed -E 's/(alpha|beta|rc|pre)/~\1/')
	DEB="dist/debian-13/populi_${DV}_amd64.deb" ;;
esac
[ -f "$DEB" ] || { echo "$DEB is missing: make pkg-debian" >&2; exit 1; }
# The image scribe's check makes, shared.
IMAGE=scribe-debian-systemd:trixie
NAME=populi-systemd-check-$$

if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
	docker build -q -t "$IMAGE" - <<'DOCKERFILE'
FROM debian:trixie
RUN apt-get update && apt-get install -y --no-install-recommends \
	systemd systemd-sysv git adduser curl ca-certificates && \
	rm -rf /var/lib/apt/lists/*
STOPSIGNAL SIGRTMIN+3
CMD ["/lib/systemd/systemd"]
DOCKERFILE
fi

docker run -d --name "$NAME" --privileged --cgroupns=host \
	-v /sys/fs/cgroup:/sys/fs/cgroup:rw --tmpfs /run --tmpfs /run/lock \
	"$IMAGE" >/dev/null
trap 'docker rm -f "$NAME" >/dev/null 2>&1' EXIT
docker cp "$DEB" "$NAME:/root/populi.deb"

docker exec -i "$NAME" sh -eu <<'CHECK'
fails=0
ok() { echo "  ok  $1"; }
no() { echo "  FAIL $1"; fails=$((fails + 1)); }
check() { d=$1; shift; if "$@" >/dev/null 2>&1; then ok "$d"; else no "$d"; fi; }

for i in $(seq 30); do
	s=$(systemctl is-system-running 2>/dev/null || true)
	[ "$s" = running ] || [ "$s" = degraded ] && break
	sleep 1
done

apt-get install -y /root/populi.deb >/tmp/apt.log 2>&1 || { cat /tmp/apt.log; exit 1; }
ok "the package installs"
check "_scribe is uid 620" sh -c '[ "$(id -u _scribe)" = 620 ]'
check "the configuration is root:_scribe 0640" sh -c '[ "$(stat -c %U:%G:%a /etc/populi/populi.yaml)" = root:_scribe:640 ]'
check "the unit verifies" systemd-analyze verify --man=no /usr/lib/systemd/system/populi.service
check "the unit is not enabled" sh -c '! systemctl is-enabled populi'
check "the unit is not started" sh -c '! systemctl is-active populi'

# A site, as scribe init would leave it, without the add-on yet.
install -d -o _scribe -g _scribe /var/lib/scribe/content
printf 'title: Check\nbase_url: http://site.test\noutput_dir: ../site-out\n' > /var/lib/scribe/content/site.yaml
chown _scribe:_scribe /var/lib/scribe/content/site.yaml
for k in signet admin; do
	echo sk_test > /etc/populi/$k.key
	chown root:_scribe /etc/populi/$k.key && chmod 0640 /etc/populi/$k.key
done
check "populi check reads it all" runuser -u _scribe -- populi check
systemctl enable --now populi >/dev/null 2>&1
sleep 2
check "the service is active" systemctl is-active populi
check "it runs as _scribe" sh -c '[ "$(stat -c %U /proc/$(systemctl show -p MainPID --value populi))" = _scribe ]'
check "it keeps its database in /var/lib/scribe/db" sh -c '[ "$(stat -c %U /var/lib/scribe/db/members.db)" = _scribe ]'
check "the database's directory is 770" sh -c '[ "$(stat -c %a /var/lib/scribe/db)" = 770 ]'
check "without the add-on it refuses" sh -c 'curl -s http://127.0.0.1:9095/membership/api/me | grep -q "membership is off"'
runuser -u _scribe -- populi init /var/lib/scribe/content >/dev/null
sleep 1
check "with it, it answers the levels" sh -c 'curl -s http://127.0.0.1:9095/membership/api/levels | grep -q "\"name\":\"basic\""'

systemctl stop populi
apt-get remove -y populi >/dev/null 2>&1
check "remove keeps the configuration" test -f /etc/populi/populi.yaml
apt-get purge -y populi >/dev/null 2>&1
check "purge removes the configuration" test ! -e /etc/populi/populi.yaml
check "and keeps scribe's user" getent passwd _scribe
check "and the database" test -f /var/lib/scribe/db/members.db

[ "$fails" = 0 ] && echo "debian-check: ok" || { echo "debian-check: $fails failures"; exit 1; }
CHECK
