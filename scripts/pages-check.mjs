// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

// pages-check.mjs: the pages' script, members.js, in a headless
// browser.
//
//   node scripts/pages-check.mjs internal/members/static/members.js
//
// This serves the add-on's pages (sign in, account, subscribe) with the
// script, and answers the member service's API itself, as each case
// sets it up: what the pages show for each state of a member and of
// their payment, and what they ask of the service.  It fails when
//
//   - the page has a script error;
//   - a page says the wrong thing, or offers the wrong buttons;
//   - a button posts the wrong request, or does not go where the
//     service says (the payment provider's pages).
//
// Playwright is not a dependency of populi: set PLAYWRIGHT to its
// index.mjs, or have it where node can import it.

import http from 'node:http'
import fs from 'node:fs'

const [script] = process.argv.slice(2)
if (!script || !fs.existsSync(script)) {
  console.error('usage: node scripts/pages-check.mjs internal/members/static/members.js')
  process.exit(2)
}
let playwright
try {
  playwright = await import(process.env.PLAYWRIGHT || 'playwright')
} catch {
  console.error('pages-check: Playwright is not installed; set PLAYWRIGHT to its index.mjs')
  process.exit(2)
}
const { chromium } = playwright.default ?? playwright

const failures = []
const fail = (msg) => { failures.push(msg); console.log('  FAIL ' + msg) }
const ok = (msg) => console.log('  ok   ' + msg)
const want = (cond, msg) => (cond ? ok(msg) : fail(msg))

// The site: each page of the add-on, the box its template writes, and
// the script as the add-on's head loads it.  /pay/* stands for the
// provider's pages.
const page = (title) => `<!doctype html><html lang="en-US"><head><meta charset="utf-8"><title>${title}</title>
<script src="/membership/members.js" defer data-service="/membership" data-signet="/account"
 data-signin="/signin.html" data-signout="/signout.html" data-manage="/account.html" data-subscribe="/subscribe.html"></script>
</head><body><h1>${title}</h1><div class="membership" id="membership"><p>Sign in</p></div></body></html>`
const site = http.createServer((req, res) => {
  const u = new URL(req.url, 'http://x')
  if (u.pathname === '/membership/members.js') {
    res.writeHead(200, { 'Content-Type': 'text/javascript' }).end(fs.readFileSync(script))
  } else if (u.pathname.endsWith('.html') || u.pathname.startsWith('/pay/')) {
    res.writeHead(200, { 'Content-Type': 'text/html' }).end(page(u.pathname))
  } else {
    res.writeHead(404).end()
  }
})
await new Promise((r) => site.listen(0, '127.0.0.1', r))
const origin = `http://127.0.0.1:${site.address().port}`

const levels = [
  { name: 'basic', label: 'Basic' },
  { name: 'supporter', label: 'Supporter', paid: true },
  { name: 'vip', label: 'VIP', paid: true },
]
const prices = {
  provider: 'stripe',
  prices: [
    { level: 'supporter', label: 'Supporter', amount: 100, currency: 'usd', interval: 'month' },
    { level: 'vip', label: 'VIP', amount: 200, currency: 'usd', interval: 'month', description: 'Everything, and the VIP posts.' },
  ],
}
const member = (over) => ({ name: 'Ann', level: 'basic', chosen: 'basic', state: 'active', since: '2026-11-01T10:00:00Z', mail: false, license: true, mail_state: 'ok', ...over })
const me = (m, over) => ({ signed_in: true, email: 'ann@example.com', member: m, levels, license: null, payments: 'stripe', addons: [], ...over })

const browser = await chromium.launch()

// One case: the page at path, the service answering api/<name> from
// answers (an object, or a function of the request body), and the
// check, given the page and the requests posted.
async function run(name, path, answers, check) {
  console.log(name)
  const ctx = await browser.newContext()
  const pg = await ctx.newPage()
  const errors = []
  pg.on('pageerror', (e) => errors.push(e.message))
  const posted = []
  await pg.route('**/membership/api/**', async (route) => {
    const req = route.request()
    const what = new URL(req.url()).pathname.replace('/membership/api/', '')
    const body = req.postData() ? JSON.parse(req.postData()) : null
    if (body !== null) posted.push({ what, body })
    let a = answers[what]
    if (typeof a === 'function') a = a(body)
    if (a === undefined) return route.fulfill({ status: 404, json: { error: 'no such thing' } })
    const [status, json] = Array.isArray(a) ? a : [200, a]
    return route.fulfill({ status, json })
  })
  await pg.goto(origin + path)
  await pg.waitForSelector('#membership[data-filled]', { timeout: 5000 }).catch(() => fail(name + ': the box was never filled'))
  try {
    await check(pg, posted)
  } catch (e) {
    fail(name + ': ' + e.message)
  }
  want(errors.length === 0, name + ': no script errors' + (errors.length ? ' (' + errors.join('; ') + ')' : ''))
  await ctx.close()
}
const text = (pg) => pg.locator('#membership').innerText()
const has = async (pg, s) => (await text(pg)).includes(s)
const buttons = (pg) => pg.locator('#membership button').allInnerTexts()

// Signing up for a paid level: the price beside it, and on to pay.
await run('signup, a paid level', '/signin.html', {
  me: me(null),
  prices,
  signup: { ok: true, level: '', pay: true },
  pay: { url: origin + '/pay/checkout' },
}, async (pg, posted) => {
  await pg.waitForFunction(() => document.querySelector('label[for=membership-level-2]').textContent.includes('$'))
  want((await pg.locator('label[for=membership-level-2]').innerText()) === 'VIP, $2.00 a month', 'the price is beside the paid level')
  want((await pg.locator('label[for=membership-level-0]').innerText()) === 'Basic', 'a free level has no price')
  want((await pg.locator('#membership-level-2-description').innerText()) === 'Everything, and the VIP posts.' &&
    (await pg.getAttribute('#membership-level-2', 'aria-describedby')) === 'membership-level-2-description', 'the provider’s description under the level, read out with it')
  want((await pg.locator('#membership-level-1-description').count()) === 0 && !(await pg.getAttribute('#membership-level-1', 'aria-describedby')), 'none for a level without one')
  await pg.check('#membership-level-2')
  want((await pg.locator('form button[type=submit]').innerText()) === 'Become a member and pay', 'the button says it goes on to pay')
  await pg.fill('#membership-name', 'Ann')
  await Promise.all([pg.waitForURL('**/pay/checkout'), pg.click('form button[type=submit]')])
  want(posted[0]?.what === 'signup' && posted[0].body.level === 'vip', 'signed up at vip')
  want(posted[1]?.what === 'pay' && posted[1].body.level === 'vip', 'then asked to pay for vip, and went to the provider')
})

await run('signup, a free level', '/signin.html', {
  me: me(null), prices, signup: { ok: true, level: 'basic', pay: false },
}, async (pg, posted) => {
  want((await pg.locator('form button[type=submit]').innerText()) === 'Become a member', 'the button only joins')
  await pg.fill('#membership-name', 'Ann')
  await Promise.all([pg.waitForURL('**/account.html'), pg.click('form button[type=submit]')])
  want(posted.length === 1 && posted[0].what === 'signup', 'no payment asked for')
})

// Back from the provider: the payment checked, the address cleaned, the
// level shown.
let paid = false
await run('back from paying', '/account.html?paid=cs_test_1', {
  me: () => me(member(paid
    ? { level: 'vip', chosen: 'vip', payment: { provider: 'stripe', status: 'active', level: 'vip', paid_through: '2027-01-04T00:00:00Z' } }
    : { level: '', chosen: 'vip', payment: { provider: 'stripe', status: '', level: '' } })),
  prices,
  'pay/done': (b) => { paid = b.session === 'cs_test_1'; return { ok: true, level: 'vip' } },
}, async (pg, posted) => {
  await pg.waitForFunction(() => document.getElementById('membership').innerText.includes('Thank you'))
  want(posted.some((p) => p.what === 'pay/done' && p.body.session === 'cs_test_1'), 'the session was handed to the service')
  want(!pg.url().includes('paid='), 'the address no longer has the session')
  want(await has(pg, 'You are now a member at the VIP level.'), 'says the level, by its label')
  want(await has(pg, 'You pay for the VIP level. It renews on'), 'says what is paid for, and when it renews')
  want((await pg.locator('.membership-facts').innerText()).includes('VIP'), 'the level in the facts')
})

await run('back before the payment completes', '/account.html?paid=cs_test_2', {
  me: me(member({ level: '', chosen: 'vip', payment: { provider: 'stripe', status: '', level: '' } })),
  prices,
  'pay/done': [409, { error: 'the payment is not complete' }],
}, async (pg) => {
  await pg.waitForFunction(() => document.getElementById('membership').innerText.includes('not complete'))
  want(await has(pg, 'your level opens within a few minutes'), 'says it opens once the provider is done')
  want((await pg.locator('.membership-facts').innerText()).includes('None yet'), 'no level yet')
})

// A member who chose a paid level and has not paid: offered to pay,
// their choice first.
await run('chose a paid level, not paid', '/account.html', {
  me: me(member({ level: '', chosen: 'vip' })), prices, pay: { url: origin + '/pay/checkout' },
}, async (pg, posted) => {
  await pg.waitForSelector('.membership-prices li')
  want(await has(pg, 'You chose the VIP level, which opens once it is paid for.'), 'says the choice waits for payment')
  const items = await pg.locator('.membership-prices li').allInnerTexts()
  want(items.length === 2 && items[0].startsWith('VIP, $2.00 a month') && items[1].startsWith('Supporter, $1.00 a month'), 'the paid levels, the chosen first: ' + JSON.stringify(items))
  want(items[0].includes('Everything, and the VIP posts.') && !items[1].includes('Everything'), 'each with the provider’s description, when it has one')
  want((await pg.getAttribute('text=Pay for VIP', 'aria-describedby')) === 'membership-price-vip-description', 'read out with its button')
  want(!(await buttons(pg)).includes('Manage payment'), 'nothing to manage before a payment')
  await Promise.all([pg.waitForURL('**/pay/checkout'), pg.click('text=Pay for VIP')])
  want(posted.some((p) => p.what === 'pay' && p.body.level === 'vip'), 'paying for vip')
})

// Paying: the renewal, a cancel, a failed payment; the provider's page.
const paying = (over) => member({ level: 'supporter', chosen: 'supporter', payment: { provider: 'stripe', status: 'active', level: 'supporter', paid_through: '2027-01-04T00:00:00Z', ...over } })
await run('paying', '/account.html', {
  me: me(paying()), prices, 'pay/portal': { url: origin + '/pay/portal' },
}, async (pg, posted) => {
  want(await has(pg, 'You pay for the Supporter level. It renews on'), 'says it renews')
  want(!(await buttons(pg)).some((b) => b.startsWith('Pay for')), 'no second payment offered')
  await Promise.all([pg.waitForURL('**/pay/portal'), pg.click('text=Manage payment')])
  want(posted.some((p) => p.what === 'pay/portal'), 'Manage payment goes to the provider’s page')
})
await run('cancelled, until the period ends', '/account.html', {
  me: me(paying({ ends: '2027-01-04T00:00:00Z' })), prices,
}, async (pg) => {
  want(await has(pg, 'You have cancelled the Supporter level. It stays yours until'), 'says when it ends')
})
await run('a failed renewal', '/account.html', {
  me: me(paying({ status: 'past_due' })), prices,
}, async (pg) => {
  want(await has(pg, 'did not go through. Update your card'), 'asks for a new card')
  want((await buttons(pg)).includes('Manage payment'), 'with the way to it')
})
await run('ended', '/account.html', {
  me: me(member({ level: 'basic', chosen: 'basic', payment: { provider: 'stripe', status: 'canceled', level: '' } })), prices,
}, async (pg) => {
  await pg.waitForSelector('.membership-prices li')
  want(await has(pg, 'Your paid level has ended.'), 'says it ended')
  want((await buttons(pg)).includes('Manage payment'), 'the payments stay to see')
})

// Given by an administrator: said so, nothing to pay.
await run('granted', '/account.html', {
  me: me(member({ level: 'vip', chosen: 'vip', granted: true })), prices,
}, async (pg) => {
  want(await has(pg, 'was given to you by the site’s administrator'), 'says it was given')
  want((await buttons(pg)).filter((b) => b.startsWith('Pay for') || b === 'Manage payment').length === 0, 'nothing to pay or manage')
})

// A site that takes no payments: as before.
await run('no payments', '/account.html', {
  me: me(member(), { payments: '' }),
}, async (pg) => {
  want((await pg.locator('.membership-payment').count()) === 0, 'no payment section')
})

// The subscribe page.
await run('subscribe, chose a paid level', '/subscribe.html', {
  me: me(member({ level: '', chosen: 'vip' })), prices,
}, async (pg) => {
  want(await has(pg, 'You chose the VIP level, which opens once it is paid for.'), 'says the chosen level waits for payment')
  want((await pg.locator('#membership a', { hasText: 'Pay for it' }).getAttribute('href')) === '/account.html', 'and where to pay')
})
await run('subscribe, a free member', '/subscribe.html', {
  me: me(member()), prices,
}, async (pg) => {
  want(await has(pg, 'at the Basic level, does not include the page you asked for. A paid level may'), 'says a paid level may')
})
await run('subscribe, paying', '/subscribe.html', {
  me: me(paying()), prices,
}, async (pg) => {
  want(!(await has(pg, 'A paid level may')), 'no offer to someone who pays')
})

// The sign-in page, for a member.
await run('signin, a member who has not paid', '/signin.html', {
  me: me(member({ level: '', chosen: 'vip' })), prices,
}, async (pg) => {
  want(await has(pg, 'You are signed in as ann@example.com, a member.'), 'no level named')
  want(await has(pg, 'You chose the VIP level, which opens once it is paid for.'), 'the level waits for payment')
})

await browser.close()
site.close()
if (failures.length) {
  console.log(`pages-check: ${failures.length} failed`)
  process.exit(1)
}
console.log('pages-check: ok')
