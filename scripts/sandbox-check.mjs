// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

// sandbox-check.mjs: payment against a real Stripe sandbox, members
// played by a headless browser on Stripe's own pages.
//
//   STRIPE_KEY=~/.config/populi/stripe-sandbox.key \
//     node scripts/sandbox-check.mjs bin/populi [case...]
//
// STRIPE_KEY is a file holding a sandbox's restricted key (rk_test_):
// the permissions populi(8) lists, and Test clocks: Write for the
// renewal and the lapse.  The sandbox is set up as populi-setup(7), PAYMENT
// says: the products, the prices with the lookup keys supporter and
// vip, and the customer portal.  A live key is refused.
//
// This starts a stub signet for the members (cookie snfmember, the
// value the member's address), populi on a site with the levels basic
// (free), supporter and vip (paid), and a small web server in front of
// both, as the site's host: the add-on's pages with members.js, and
// /membership/ handed to populi.  Then each case plays a member: signs
// up, pays on Stripe's Checkout with Stripe's test cards, changes or
// cancels on the customer portal, deletes the account; and checks what
// the pages, populi and Stripe say.  The customers and test clocks it
// made are deleted at the end.
//
// KEEP=1 keeps the run's directory (screenshots, populi's log) when it
// passes too.  Playwright is not a dependency of populi: set PLAYWRIGHT
// to its index.mjs.  It needs the network (Stripe), and takes minutes: the
// poller reads Stripe's events every minute.

import http from 'node:http'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { spawn, execFileSync } from 'node:child_process'

const [bin, ...only] = process.argv.slice(2)
const keyFile = (process.env.STRIPE_KEY || '').replace(/^~/, os.homedir())
if (!bin || !fs.existsSync(bin) || !keyFile || !fs.existsSync(keyFile)) {
  console.error('usage: STRIPE_KEY=file node scripts/sandbox-check.mjs bin/populi [case...]')
  process.exit(2)
}
const key = fs.readFileSync(keyFile, 'utf8').trim()
if (!key.startsWith('rk_test_') && !key.startsWith('sk_test_')) {
  console.error('sandbox-check: STRIPE_KEY must be a sandbox key (rk_test_)')
  process.exit(2)
}
let playwright
try {
  playwright = await import(process.env.PLAYWRIGHT || 'playwright')
} catch {
  console.error('sandbox-check: Playwright is not installed; set PLAYWRIGHT to its index.mjs')
  process.exit(2)
}
const { chromium } = playwright.default ?? playwright

const failures = []
const fail = (msg) => { failures.push(msg); console.log('  FAIL ' + msg) }
const ok = (msg) => console.log('  ok   ' + msg)
const want = (cond, msg) => (cond ? ok(msg) : fail(msg))
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

// --- Stripe, for the checks and the cleaning up --------------------------

const VERSION = '2026-11-18.endive'
async function stripe(method, p, form) {
  const body = form ? new URLSearchParams(form).toString() : undefined
  const res = await fetch('https://api.stripe.com' + p, {
    method,
    headers: { Authorization: 'Bearer ' + key, 'Stripe-Version': VERSION, ...(body ? { 'Content-Type': 'application/x-www-form-urlencoded' } : {}) },
    body,
  })
  const out = await res.json()
  if (!res.ok) throw new Error(`stripe ${method} ${p}: ${res.status} ${out.error?.message}`)
  return out
}
const made = { customers: new Set(), clocks: new Set() }

// --- the site -----------------------------------------------------------------

const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'sandbox-check-'))
const shots = path.join(dir, 'shots')
fs.mkdirSync(shots)
const write = (p, s, mode) => { fs.mkdirSync(path.dirname(path.join(dir, p)), { recursive: true }); fs.writeFileSync(path.join(dir, p), s, { mode }) }
const freePort = () => new Promise((resolve) => { const s = http.createServer(); s.listen(0, '127.0.0.1', () => { const p = s.address().port; s.close(() => resolve(p)) }) })
const sitePort = await freePort()
const origin = `http://127.0.0.1:${sitePort}`

write('content/site.yaml', `title: Sandbox Notes\nbase_url: ${origin}\n`)
write('content/addons/populi/addon.yaml', 'contract: 1\nrestricted: {dir: members}\npages:\n  - {role: signin, slug: signin}\n  - {role: signout, slug: signout}\n  - {role: manage, slug: account}\n  - {role: subscribe, slug: subscribe}\ndata: membership.yaml\n')
write('content/addons/populi/membership.yaml', `levels:
  - name: basic
    label: Basic
  - name: supporter
    label: Supporter
    includes: [basic]
    paid: yes
  - name: vip
    label: VIP
    includes: [supporter]
    paid: yes
free: basic
`)
write('out/members/.access.json', '{"club":["basic"],"backers":["supporter"],"gold":["vip"]}')
write('members.key', 'sk_m\n', 0o600)
write('stripe.key', key + '\n', 0o600)

// The members' signet: a session is the member's address.
const members = new Set()
const signet = http.createServer((req, res) => {
  let body = ''
  req.on('data', (c) => (body += c))
  req.on('end', () => {
    const v = (JSON.parse(body || '{}').cookie || '').replace('snfmember=', '')
    if (!members.has(v)) return res.writeHead(401).end('{"valid":false,"error":"session not found"}')
    res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ valid: true, user: v, claims: {} }))
  })
})
await new Promise((r) => signet.listen(0, '127.0.0.1', r))

const populiPort = await freePort()
write('populi.yaml', `listen: 127.0.0.1:${populiPort}
content: content
out: out
database: db/members.db
signet:
  validate_url: http://127.0.0.1:${signet.address().port}/api/v1/validate
  api_key_file: members.key
  cookie: snfmember
  cache: 0s
payment:
  provider: stripe
  poll: 1m
  stripe:
    key_file: stripe.key
`)
fs.mkdirSync(path.join(dir, 'db'), { mode: 0o770 })
const config = path.join(dir, 'populi.yaml')
const svc = spawn(path.resolve(bin), ['serve', '--config', config], { stdio: ['ignore', 'ignore', 'pipe'] })
let log = ''
svc.stderr.on('data', (d) => (log += d))

// The site's host: the add-on's pages, and /membership/ to populi.
const page = (title) => `<!doctype html><html lang="en-US"><head><meta charset="utf-8"><title>${title}</title>
<script src="/membership/members.js" defer data-service="/membership" data-signet="/account"
 data-signin="/signin.html" data-signout="/signout.html" data-manage="/account.html" data-subscribe="/subscribe.html"></script>
</head><body><h1>${title}</h1><div class="membership" id="membership"><p>Sign in</p></div></body></html>`
const site = http.createServer((req, res) => {
  const u = new URL(req.url, origin)
  if (u.pathname.startsWith('/membership/')) {
    const up = http.request({ host: '127.0.0.1', port: populiPort, path: req.url, method: req.method, headers: req.headers }, (r) => {
      res.writeHead(r.statusCode, r.headers)
      r.pipe(res)
    })
    up.on('error', () => res.writeHead(502).end())
    return req.pipe(up)
  }
  if (/^\/(signin|signout|account|subscribe)\.html$/.test(u.pathname)) return res.writeHead(200, { 'Content-Type': 'text/html' }).end(page(u.pathname.slice(1, -5)))
  res.writeHead(404).end()
})
await new Promise((r) => site.listen(sitePort, '127.0.0.1', r))
for (let i = 0; i < 50; i++) {
  try { await fetch(origin + '/membership/api/me'); break } catch { await sleep(100) }
}

// --- members -------------------------------------------------------------------

const run = Date.now().toString(36)
const address = (who) => `${who}+${run}@sandbox-check.test`
async function me(email) {
  const res = await fetch(origin + '/membership/api/me', { headers: { Cookie: 'snfmember=' + email } })
  return res.json()
}
// The member's record as populi keeps it, through populi's own
// database (read only).
function record(email) {
  const out = execFileSync('sqlite3', ['-json', path.join(dir, 'db/members.db'),
    `SELECT level, provider_customer AS customer, provider_subscription AS subscription, pay_status AS status, pay_level AS pay_level, paid_through, pay_ends FROM members WHERE email = '${email}'`]).toString()
  return (out.trim() ? JSON.parse(out) : [])[0] || null
}
function sync() {
  execFileSync(path.resolve(bin), ['payment', 'sync', '--config', config], { stdio: 'ignore' })
}
// waitFor polls fn until it answers true, for up to ms.
async function waitFor(fn, ms, what) {
  const end = Date.now() + ms
  for (;;) {
    if (await fn()) return true
    if (Date.now() > end) { fail('timed out: ' + what); return false }
    await sleep(2000)
  }
}

const browser = await chromium.launch()
const open = []
async function member(who) {
  const email = address(who)
  members.add(email)
  const ctx = await browser.newContext({ locale: 'en-US' })
  await ctx.addCookies([{ name: 'snfmember', value: email, url: origin }])
  const pg = await ctx.newPage()
  pg.setDefaultTimeout(30000)
  pg.on('pageerror', (e) => fail(`${who}: script error: ${e.message}`))
  const m = { who, email, ctx, pg, shot: (name) => pg.screenshot({ path: path.join(shots, `${who}-${name}.png`), fullPage: true }) }
  open.push(m)
  return m
}
async function signUp(m, level) {
  await m.pg.goto(origin + '/signin.html')
  await m.pg.fill('#membership-name', 'Sandbox ' + m.who)
  await m.pg.locator('#membership input[name=level]').and(m.pg.locator(`[value="${level}"]`)).check()
  await m.pg.click('#membership form button[type=submit]')
}

// Stripe's Checkout: the card, and pay.  The form is Stripe's payment
// element, in a frame of its own; the card is one of an accordion of
// payment methods, and Link's "save my information" is left off.
function elements(pg) {
  return pg.frames().find((f) => f.url().includes('elements-inner-habanero'))
}
async function checkout(m, card, opts = {}) {
  const pg = m.pg
  await pg.waitForURL(/checkout\.stripe\.com/, { timeout: 30000 })
  let f
  await waitFor(async () => (f = elements(pg)) && (await f.getByText('Card', { exact: true }).count()) > 0, 30000, m.who + ': Checkout\'s payment form')
  await m.shot('checkout')
  if (!(await f.locator('#payment-numberInput').isVisible().catch(() => false))) await f.getByText('Card', { exact: true }).first().click()
  await f.locator('#payment-numberInput').fill(card)
  await f.locator('#payment-expiryInput').fill('12 / 34')
  await f.locator('#payment-cvcInput').fill('123')
  if (await f.locator('#payment-nameInput').isVisible().catch(() => false)) await f.locator('#payment-nameInput').fill('Sandbox ' + m.who)
  if (await f.locator('#payment-postalCodeInput').isVisible().catch(() => false)) await f.locator('#payment-postalCodeInput').fill('10001')
  const link = f.locator('#payment-linkOptInInput')
  if (await link.isVisible().catch(() => false) && (await link.isChecked())) await link.uncheck()
  await f.locator('[data-testid=payment-form-submit-button]').click()
  if (opts.after) await opts.after(pg, f)
}

// --- the cases -------------------------------------------------------------------
//
// In order, sharing their members: Ann pays, upgrades, downgrades and
// leaves; Bob's card is declined; Cara's bank asks for 3-D Secure, and
// she cancels; Dan, on a test clock, renews and then lapses.

const cases = {}
const who = {}
const text = (m) => m.pg.locator('#membership').innerText()
async function backPaid(m) {
  await m.pg.waitForURL(origin + '/account.html**', { timeout: 120000 })
  await m.pg.locator('#membership', { hasText: 'Thank you' }).waitFor()
  await m.shot('paid')
}

// Paying for a level with a card that works: back on the account page,
// the level open.
cases.pay = async () => {
  const m = (who.ann = await member('ann'))
  await signUp(m, 'supporter')
  await checkout(m, '4242424242424242')
  await backPaid(m)
  const t = await text(m)
  want(t.includes('You are now a member at the Supporter level.'), 'ann: back from Checkout, the page says the level')
  want(t.includes('You pay for the Supporter level. It renews on'), 'ann: and when it renews')
  const r = record(m.email)
  want(r.status === 'active' && r.pay_level === 'supporter' && r.subscription.startsWith('sub_'), 'ann: populi has the subscription: ' + JSON.stringify(r))
  const s = await stripe('GET', '/v1/subscriptions/' + r.subscription)
  want(s.status === 'active' && s.metadata.populi_member === m.email, 'ann: Stripe has it, for her')
}

// A card that is declined: Checkout says so, and nothing opens.
cases.declined = async () => {
  const m = (who.bob = await member('bob'))
  await signUp(m, 'vip')
  await checkout(m, '4000000000000002')
  const f = elements(m.pg)
  await f.getByText(/declined/i).first().waitFor({ timeout: 30000 })
  await m.shot('declined')
  ok('bob: Checkout says the card was declined')
  await m.pg.goto(origin + '/account.html')
  await m.pg.locator('.membership-payment').waitFor()
  const t = await text(m)
  want(t.includes('You chose the VIP level, which opens once it is paid for.'), 'bob: his page says VIP waits for payment')
  const r = record(m.email)
  want(r.subscription === '' && (await me(m.email)).member.level === 'basic', 'bob: no subscription, and he reads as the free level')
}

// A card whose bank asks for 3-D Secure: the challenge, completed.
cases.threeds = async () => {
  const m = (who.cara = await member('cara'))
  await signUp(m, 'vip')
  await checkout(m, '4000002500003155', {
    after: async (pg) => {
      let btn = null
      await waitFor(async () => {
        for (const fr of pg.frames()) {
          const b = fr.locator('#test-source-authorize-3ds')
          if (await b.count().catch(() => 0)) { btn = b; return true }
        }
        return false
      }, 60000, 'cara: the 3-D Secure challenge')
      await m.shot('3ds')
      await btn.click()
    },
  })
  await backPaid(m)
  want((await text(m)).includes('You pay for the VIP level.'), 'cara: through 3-D Secure, VIP is hers')
}

// The customer portal, from the account page.
async function portal(m) {
  await m.pg.goto(origin + '/account.html')
  await m.pg.locator('#membership button', { hasText: 'Manage payment' }).click()
  await m.pg.waitForURL(/billing\.stripe\.com/, { timeout: 30000 })
  await m.pg.waitForLoadState('domcontentloaded')
  await m.pg.waitForTimeout(3000)
  await m.shot('portal')
}

const buttonsOf = (pg) => pg.locator('button, a, [role=button], [role=radio]').evaluateAll((es) => es.filter((e) => e.offsetParent).map((e) => `${e.tagName}[${e.getAttribute('data-testid') || e.getAttribute('data-test') || ''}] ${(e.innerText || e.getAttribute('aria-label') || '').trim().slice(0, 40).replace(/\n/g, ' ')}`))

// The member's plan in the portal, then one of its actions.
async function plan(m, action) {
  await portal(m)
  await m.pg.locator('[data-testid^=overview-active-plan-]').first().click()
  await m.pg.locator(`[data-testid=${action}]`).click()
  await m.pg.waitForTimeout(3000)
}

// On to another plan in the portal, confirmed.
async function changePlan(m, to) {
  await plan(m, 'update-subscription-button')
  await m.pg.locator('div', { has: m.pg.getByText(to, { exact: true }) }).getByText('Select plan', { exact: true }).last().click()
  await m.pg.getByText('Confirm your update').waitFor()
  const t = (await m.pg.locator('main').innerText()).replace(/\n+/g, ' / ')
  await m.shot('confirm-' + to)
  await m.pg.getByText(/^Confirm( and pay)?$/).first().click()
  await m.pg.waitForURL((u) => !/subscriptions\/.*\/update/.test(u.pathname), { timeout: 60000 }).catch(() => {})
  await m.pg.waitForTimeout(3000)
  return t
}
// The poller reading Stripe's events (every minute) until fn holds.
const viaEvents = (fn, what) => waitFor(fn, 150000, what + ' (read from Stripe\'s events)')

// Upgrading: the difference charged at once, the level at once.
cases.upgrade = async () => {
  const m = who.ann
  const t = await changePlan(m, 'VIP')
  want(/Amount due today \/ Amount due \/ \$[0-9.]+/.test(t) && !t.includes('Amount due today / Amount due / $0.00'), 'ann: the portal charges the difference today: ' + (t.match(/Amount due today[^V]*/) || [''])[0])
  if (await viaEvents(() => record(m.email).pay_level === 'vip', 'ann at VIP')) ok('ann: populi reads the upgrade from Stripe\'s events')
  want((await me(m.email)).member.level === 'vip', 'ann: she reads as VIP')
  const ev = execFileSync('sqlite3', [path.join(dir, 'db/members.db'), `SELECT count(*) FROM pay_events WHERE email = '${m.email}'`]).toString().trim()
  want(Number(ev) > 0, `ann: the events are kept (${ev})`)
}

// Downgrading: scheduled for the period's end; VIP until then.
cases.downgrade = async () => {
  const m = who.ann
  const t = await changePlan(m, 'Supporter')
  want(/Starting [A-Z][a-z]{2} \d+, \d{4}/.test(t), 'ann: the portal says the downgrade starts at the renewal: ' + (t.match(/Starting [^/]*/) || [''])[0])
  const sub = await stripe('GET', '/v1/subscriptions/' + record(m.email).subscription)
  want(!!sub.schedule && sub.items.data[0].price.lookup_key === 'vip', 'ann: Stripe keeps VIP now, the change scheduled')
  sync()
  want(record(m.email).pay_level === 'vip' && (await me(m.email)).member.level === 'vip', 'ann: populi keeps VIP until then')
}

// Cancelling: at the period's end; the page says when.
cases.cancel = async () => {
  const m = who.cara
  await plan(m, 'cancel-subscription-button')
  await m.shot('cancel')
  await m.pg.getByText(/^Cancel (plan|subscription)$/).last().click()
  await m.pg.waitForTimeout(3000)
  // A reason may be asked; skipped.
  const skip = m.pg.getByText(/^(Skip|No thanks)$/)
  if (await skip.count()) await skip.first().click()
  await m.shot('cancelled')
  if (await viaEvents(() => !!record(m.email).pay_ends, 'cara\'s cancel')) ok('cara: populi reads the cancel from Stripe\'s events')
  await m.pg.goto(origin + '/account.html')
  await m.pg.locator('.membership-payment').waitFor()
  want((await text(m)).includes('You have cancelled the VIP level. It stays yours until'), 'cara: her page says VIP stays hers until the period\'s end')
  want((await me(m.email)).member.level === 'vip', 'cara: she still reads as VIP')
}

// Deleting the account: the subscription cancelled at once.
cases.delete = async () => {
  const m = who.ann
  const sub = record(m.email).subscription
  await m.pg.goto(origin + '/account.html')
  await m.pg.getByRole('button', { name: 'Delete my account…', exact: true }).click()
  await m.pg.locator('#membership button', { hasText: 'Yes, delete my account' }).click()
  await m.pg.locator('#membership', { hasText: 'Your account is closed' }).waitFor()
  const s = await stripe('GET', '/v1/subscriptions/' + sub)
  want(s.status === 'canceled', 'ann: deleting her account cancelled her subscription at Stripe at once')
  want(record(m.email).subscription === '', 'ann: populi no longer has it')
}

// A test clock: Stripe's time for Dan's customer, moved on by hand.
async function advance(clock, to) {
  await stripe('POST', `/v1/test_helpers/test_clocks/${clock}/advance`, { frozen_time: String(to) })
  await waitFor(async () => (await stripe('GET', '/v1/test_helpers/test_clocks/' + clock)).status === 'ready', 180000, 'the test clock')
}
const unix = (iso) => Math.floor(new Date(iso).getTime() / 1000)

// Dan, on a test clock: pays, renews a month later, then his card
// fails at the next renewal and Stripe gives up.  populi's own time is
// the real one, so a lapse shows here as the status Stripe ends on.
cases.renewal = async () => {
  const m = (who.dan = await member('dan'))
  const clock = (await stripe('POST', '/v1/test_helpers/test_clocks', { frozen_time: String(Math.floor(Date.now() / 1000)), name: 'sandbox-check ' + run })).id
  made.clocks.add(clock)
  const cus = (await stripe('POST', '/v1/customers', { email: m.email, name: 'Sandbox dan', test_clock: clock })).id
  // A member at basic, whose customer is the one on the clock: set in
  // this run's own database, as populi would have made it.
  await signUp(m, 'basic')
  await m.pg.waitForURL(origin + '/account.html**')
  execFileSync('sqlite3', [path.join(dir, 'db/members.db'), `UPDATE members SET provider = 'stripe', provider_customer = '${cus}' WHERE email = '${m.email}'`])
  await m.pg.goto(origin + '/account.html')
  await m.pg.getByRole('button', { name: 'Pay for Supporter' }).click()
  await checkout(m, '4242424242424242')
  await backPaid(m)
  const first = record(m.email)
  want(first.status === 'active' && first.pay_level === 'supporter', 'dan: paid, on the clock')

  // A month on: renewed.
  await advance(clock, unix(first.paid_through) + 86400)
  if (await viaEvents(() => record(m.email).paid_through > first.paid_through, 'dan\'s renewal')) {
    const r = record(m.email)
    want(r.status === 'active' && unix(r.paid_through) - unix(first.paid_through) > 27 * 86400, `dan: renewed, paid to ${r.paid_through} (was ${first.paid_through})`)
  }

  // His card now fails: the next renewal is past due.
  const sub = record(m.email).subscription
  const pm = (await stripe('POST', '/v1/payment_methods/pm_card_chargeCustomerFail/attach', { customer: cus })).id
  await stripe('POST', '/v1/subscriptions/' + sub, { default_payment_method: pm })
  const second = record(m.email)
  await advance(clock, unix(second.paid_through) + 3600)
  if (await viaEvents(() => record(m.email).status === 'past_due', 'dan past due')) {
    ok('dan: the failed renewal is past due')
    await m.pg.goto(origin + '/account.html')
    await m.pg.locator('.membership-payment').waitFor()
    want((await text(m)).includes('did not go through. Update your card'), 'dan: his page asks for a new card')
  }
  // Stripe's retries run out (up to 2 weeks), and it ends as the
  // account's revenue recovery says.
  await advance(clock, unix(second.paid_through) + 20 * 86400)
  await viaEvents(() => record(m.email).status !== 'past_due', 'dan after the retries')
  const last = record(m.email)
  const level = (await me(m.email)).member.level
  console.log(`    dan: after the retries Stripe says ${last.status || '(ended)'}; he reads as ${level || 'no level'}`)
  want(['canceled', 'unpaid', ''].includes(last.status) ? level === 'basic' : true, 'dan: an ended subscription leaves him the free level')
}

const chosen = only.length ? only : Object.keys(cases)
for (const name of chosen) {
  console.log(name)
  try {
    await cases[name]()
  } catch (e) {
    fail(`${name}: ${e.message.split('\n')[0]}`)
    for (const m of open) await m.shot('failed-' + name).catch(() => {})
    console.log('    ' + e.stack.split('\n').filter((l) => l.includes('sandbox-check')).slice(0, 2).join(' | '))
  }
}

// --- cleaning up -------------------------------------------------------------------

await browser.close()
// Every customer populi made, whatever became of its case.
try {
  const out = execFileSync('sqlite3', [path.join(dir, 'db/members.db'), "SELECT provider_customer FROM members WHERE provider_customer != ''"]).toString()
  for (const c of out.split('\n').filter(Boolean)) made.customers.add(c)
} catch {}
for (const c of made.customers) await stripe('DELETE', '/v1/customers/' + c).catch((e) => console.log('  (cleaning up) ' + e.message))
for (const c of made.clocks) await stripe('DELETE', '/v1/test_helpers/test_clocks/' + c).catch((e) => console.log('  (cleaning up) ' + e.message))
svc.kill()
site.close()
signet.close()
if (failures.length) {
  console.log(`sandbox-check: ${failures.length} failed; screenshots and populi's log in ${dir}`)
  fs.writeFileSync(path.join(dir, 'populi.log'), log)
  process.exit(1)
}
fs.writeFileSync(path.join(dir, 'populi.log'), log)
if (process.env.KEEP) console.log('sandbox-check: kept ' + dir)
else fs.rmSync(dir, { recursive: true, force: true })
console.log('sandbox-check: ok')
