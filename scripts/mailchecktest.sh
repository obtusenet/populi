#!/bin/sh
# Copyright (c) 2026 Obtuse Networking LLC
# SPDX-License-Identifier: MIT
# Tests examples/mail/mail-check against a dig that answers from a table:
# what it says of a domain set up well, of one set up badly, and of the
# cases between.  Nothing is looked up.
set -u
cd "$(dirname "$0")/.." || exit 1
CHECK=$(pwd)/examples/mail/mail-check
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
fails=0
no() { echo "mailchecktest: $*" >&2; fails=$((fails + 1)); }

# The fake dig: "+short [@server] TYPE NAME" or "+short [@server] -x IP",
# answered from $T/dns, lines of "TYPE NAME answer".
cat > "$T/dig" <<'DIG'
#!/bin/sh
type= name=
while [ $# -gt 0 ]; do
	case $1 in
	+* | @*) ;;
	-x) type=PTR name=$2; shift ;;
	*) if [ -z "$type" ]; then type=$1; else name=$1; fi ;;
	esac
	shift
done
awk -v t="$type" -v n="$name" '$1 == t && $2 == n { $1 = ""; $2 = ""; sub(/^  /, ""); print }' "$DNS"
DIG
chmod 755 "$T/dig"

# run name args...: mail-check with the fake dig and the table $T/dns.
run() {
	DIG="$T/dig" DNS="$T/dns" sh "$CHECK" "$@" > "$T/out" 2>&1
	echo $? > "$T/status"
}
has() { grep -q -- "$1" "$T/out" || no "$2: lacks \"$1\":
$(cat "$T/out")"; }
status() { [ "$(cat "$T/status")" = "$1" ] || no "$2: exit $(cat "$T/status"), want $1"; }

# ---- a domain set up well, sending from its own address
cat > "$T/dns" <<'EOF'
MX good.example 10 mx.good.example.
TXT good.example "v=spf1 ip4:192.0.2.10 -all"
TXT good.example "google-site-verification=x"
TXT s1._domainkey.good.example "v=DKIM1; k=rsa; " "p=MIGfMA0GCSq"
TXT _dmarc.good.example "v=DMARC1; p=reject; rua=mailto:d@good.example"
PTR 192.0.2.10 mail.good.example.
A mail.good.example 192.0.2.10
TXT _mta-sts.good.example "v=STSv1; id=1"
TXT _smtp._tls.good.example "v=TLSRPTv1; rua=mailto:t@good.example"
EOF
run -s s1 -i 192.0.2.10 good.example
status 0 "good"
for want in "ok    MX: mx.good.example" "ok    SPF: v=spf1 ip4:192.0.2.10 -all" "ok    SPF: -all" "ok    SPF: 192.0.2.10 passes (ip4:192.0.2.10 in good.example)" \
	"ok    DKIM: a key at s1._domainkey.good.example" "ok    DMARC: policy reject" "ok    rDNS: 192.0.2.10 is mail.good.example, which points back" \
	"ok    MTA-STS: published" "ok    TLS-RPT: published" "0 failed, 0 to look at"; do
	has "$want" "good"
done

# ---- one set up badly
cat > "$T/dns" <<'EOF'
TXT bad.example "v=spf1 +all"
TXT bad.example "v=spf1 a -all"
TXT _dmarc.bad.example "v=DMARC1; rua=mailto:d@bad.example"
PTR 192.0.2.20 other.example.
A other.example 192.0.2.99
EOF
run -s s1 -i 192.0.2.20 bad.example
status 1 "bad"
for want in "FAIL  MX: none, and no address" "FAIL  SPF: 2 v=spf1 records" "FAIL  DKIM: no key at s1._domainkey.bad.example" \
	"FAIL  DMARC: no p= policy" "FAIL  rDNS: 192.0.2.20 is other.example, but other.example does not point back"; do
	has "$want" "bad"
done

# ---- between: a subdomain under its parent's DMARC, no all, a private
# address, no DKIM selector given
cat > "$T/dns" <<'EOF'
A news.mid.example 192.0.2.30
TXT news.mid.example "v=spf1 mx"
TXT _dmarc.mid.example "v=DMARC1; p=quarantine; sp=none; aspf=s"
EOF
run -i 10.1.2.3 news.mid.example
status 0 "mid"
for want in "warn  MX: none; mail to news.mid.example goes to its own address" "warn  SPF: no all at the end" \
	"warn  SPF: 10.1.2.3 is a private address" "warn  DKIM: no key at the usual selectors" \
	"ok    DMARC: news.mid.example has none of its own; mid.example's applies" "warn  DMARC: policy none" "note  DMARC: strict SPF alignment" \
	"warn  rDNS: 10.1.2.3 is a private address"; do
	has "$want" "mid"
done

# ---- Mailgun: its include and its tracking CNAME
cat > "$T/dns" <<'EOF'
MX mg.example 10 mxa.mailgun.org.
TXT mg.example "v=spf1 include:mailgun.org ~all"
TXT mx._domainkey.mg.example "k=rsa; p=MIGfMA0"
TXT _dmarc.mg.example "v=DMARC1; p=none"
CNAME email.mg.example mailgun.org.
EOF
run -p mailgun -T mg.example
status 0 "mailgun"
for want in "ok    SPF: includes Mailgun" "ok    DKIM: a key at mx._domainkey.mg.example" "ok    tracking: email.mg.example is mailgun.org"; do
	has "$want" "mailgun"
done
cat > "$T/dns" <<'EOF'
TXT mg2.example "v=spf1 -all"
EOF
run -p mailgun -T mg2.example
status 1 "mailgun without"
has "FAIL  SPF: no include:mailgun.org" "mailgun without"
has "FAIL  tracking: no CNAME at email.mg2.example" "mailgun without"

# ---- SPF evaluated as a receiver would: includes, a, mx, prefixes,
# redirect, qualifiers, IPv6, the lookup limit, what it cannot evaluate
cat > "$T/dns" <<'EOF'
TXT spf.example "v=spf1 ip4:198.51.100.0/24 include:_spf.prov.example a:web.spf.example/30 mx//64 redirect=_rest.spf.example"
TXT _spf.prov.example "v=spf1 include:_net.prov.example ~all"
TXT _net.prov.example "v=spf1 ip4:203.0.113.128/25 ip6:2001:db8:1::/48 -all"
A web.spf.example 192.0.2.66
MX spf.example 10 mx1.spf.example.
AAAA mx1.spf.example 2001:db8:2:3::25
TXT _rest.spf.example "v=spf1 ip4:192.0.2.200 ~all"
A out.spf.example 203.0.113.200
A out.spf.example 192.0.2.250
EOF
spf() { run -i "$1" spf.example; has "$2" "spf $1"; }
spf 198.51.100.7 "ok    SPF: 198.51.100.7 passes (ip4:198.51.100.0/24 in spf.example)"
spf 203.0.113.200 "ok    SPF: 203.0.113.200 passes (include:_spf.prov.example (include:_net.prov.example (ip4:203.0.113.128/25 in _net.prov.example)"
spf 2001:db8:1:ffff::9 "ok    SPF: 2001:db8:1:ffff::9 passes (include:_spf.prov.example"
spf 192.0.2.65 "ok    SPF: 192.0.2.65 passes (a:web.spf.example/30 in spf.example)"
spf 192.0.2.68 "FAIL  SPF: 192.0.2.68 softfails (~all in _rest.spf.example)"
spf 2001:db8:2:3::77 "ok    SPF: 2001:db8:2:3::77 passes (mx//64 in spf.example)"
spf 2001:db8:2:4::1 "FAIL  SPF: 2001:db8:2:4::1 softfails (~all in _rest.spf.example)"
spf 192.0.2.200 "ok    SPF: 192.0.2.200 passes (ip4:192.0.2.200 in _rest.spf.example)"
# include (and its include), a, mx, redirect: 5 lookups.
has "note  SPF: 5 of the 10 DNS lookups used for 192.0.2.200" "spf lookups"
# A name, taken as its addresses: each is checked.
run -i out.spf.example spf.example
status 1 "spf a name"
has "note  address: out.spf.example is 203.0.113.200 192.0.2.250" "spf a name"
has "ok    SPF: 203.0.113.200 passes" "spf a name"
has "FAIL  SPF: 192.0.2.250 softfails" "spf a name"
# The receiver's 10 lookups: an include chain longer than that is an
# error.
: > "$T/dns"
i=0
while [ $i -lt 12 ]; do
	echo "TXT l$i.example \"v=spf1 include:l$((i + 1)).example -all\"" >> "$T/dns"
	i=$((i + 1))
done
echo 'TXT l12.example "v=spf1 ip4:192.0.2.1 -all"' >> "$T/dns"
run -i 192.0.2.1 l0.example
status 1 "spf lookups past 10"
has "FAIL  SPF: 192.0.2.1: a permanent error, receivers count it as no SPF: more than 10 DNS lookups" "spf lookups past 10"
# A fail; a macro it cannot evaluate; an include with no record.
cat > "$T/dns" <<'EOF'
TXT m.example "v=spf1 exists:%{i}._spf.m.example -ip4:192.0.2.9 include:gone.example ?all"
EOF
run -i 192.0.2.9 m.example
has "FAIL  SPF: 192.0.2.9 fails (-ip4:192.0.2.9 in m.example)" "spf fail"
has "warn  SPF: not evaluated: exists:%{i}._spf.m.example in m.example has a macro" "spf macro"
run -i 192.0.2.10 m.example
has "a permanent error, receivers count it as no SPF: include:gone.example in m.example: no SPF record at gone.example" "spf missing include"

# ---- -f: the From domain's DMARC, and whether SPF or DKIM aligns
cat > "$T/dns" <<'EOF'
TXT sandbox1.mailgun.example "v=spf1 include:mailgun.org ~all"
TXT mx._domainkey.sandbox1.mailgun.example "k=rsa; p=MIGfMA0"
TXT _dmarc.shop.example "v=DMARC1; p=quarantine; sp=quarantine; aspf=s; rua=mailto:d@shop.example"
TXT mg.shop.example "v=spf1 include:mailgun.org ~all"
TXT mx._domainkey.mg.shop.example "k=rsa; p=MIGfMA0"
TXT _dmarc.open.example "v=DMARC1; p=none"
EOF
# The sandbox: neither aligns with x1.shop.example, under quarantine.
run -p mailgun -f x1.shop.example sandbox1.mailgun.example
status 1 "align sandbox"
has "mail-check: sandbox1.mailgun.example, From x1.shop.example (provider mailgun)" "align sandbox"
has "ok    DMARC: x1.shop.example has none of its own; shop.example's applies" "align sandbox"
has "FAIL  alignment: neither SPF for sandbox1.mailgun.example nor DKIM d=sandbox1.mailgun.example aligns with the From domain x1.shop.example (aspf=s, adkim=r): DMARC fails, and receivers put the mail in spam" "align sandbox"
has "note  alignment: send from an address at sandbox1.mailgun.example" "align sandbox"
# A Mailgun domain under the From domain: DKIM aligns (relaxed), SPF
# does not (strict).
run -p mailgun -f shop.example mg.shop.example
has "ok    alignment: DKIM d=mg.shop.example aligns with the From domain shop.example, so DMARC can pass" "align subdomain"
# No policy to speak of: a warning.
run -p mailgun -f open.example sandbox1.mailgun.example
has "warn  alignment: neither SPF" "align none"
has "the policy asks nothing of receivers" "align none"
run -f "bad domain" x.example
status 2 "align bad -f"

# ---- usage, and no dig
run
status 2 "no domain"
run -p pigeon x.example
status 2 "a provider it does not know"
run "not a domain"
status 2 "not a domain"
DIG=/nonexistent/dig sh "$CHECK" x.example > "$T/out" 2>&1
[ $? = 2 ] && grep -q "dig(1) is needed" "$T/out" || no "no dig: $(cat "$T/out")"

if [ "$fails" -gt 0 ]; then
	echo "mailchecktest: $fails failures" >&2
	exit 1
fi
echo "mailchecktest: ok"
