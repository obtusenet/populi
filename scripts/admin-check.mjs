// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

// members-check.mjs: the members' administration panel in a headless
// browser, against the real populi.
//
//   node scripts/members-check.mjs BIN
//
// BIN is bin/populi (make build).  This starts two stub
// signets (the members': cookie snfmember, the editors': cookie
// signetid, whose "boss" session has the claim members: admin), a site,
// and populi on them, signs up two members through the member
// API, and then, as boss, uses the panel: it fails when
//
//   - the page has a script error, or the CSP refuses something;
//   - a change made in the panel does not reach the database (read back
//     through the API);
//   - the page scrolls sideways on a phone, or its text is below 4.5:1
//     contrast, in light or dark.
//
// Playwright is not a dependency of populi: set PLAYWRIGHT to its
// index.mjs, or have it where node can import it.

import http from 'node:http'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { spawn } from 'node:child_process'

const [bin] = process.argv.slice(2)
if (!bin || !fs.existsSync(bin)) {
  console.error('usage: node scripts/admin-check.mjs bin/populi (make build first)')
  process.exit(2)
}
let playwright
try {
  playwright = await import(process.env.PLAYWRIGHT || 'playwright')
} catch {
  console.error('admin-check: Playwright is not installed; set PLAYWRIGHT to its index.mjs')
  process.exit(2)
}
const { chromium } = playwright.default ?? playwright

const failures = []
const fail = (msg) => { failures.push(msg); console.log('  FAIL ' + msg) }
const ok = (msg) => console.log('  ok   ' + msg)
const want = (cond, msg) => (cond ? ok(msg) : fail(msg))

// A stub signet: POST /api/v1/validate with {"cookie": "<name>=<value>"},
// the value being the account; claims from the map.
function signet(cookie, claims) {
  const server = http.createServer((req, res) => {
    let body = ''
    req.on('data', (c) => (body += c))
    req.on('end', () => {
      const v = (JSON.parse(body || '{}').cookie || '').replace(cookie + '=', '')
      if (!v || !(v in claims)) {
        res.writeHead(401).end('{"valid":false,"error":"session not found"}')
        return
      }
      res.writeHead(200, { 'Content-Type': 'application/json' })
      res.end(JSON.stringify({ valid: true, user: v.includes('@') ? v : v + '@editors.test', claims: claims[v] }))
    })
  })
  return new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve(server)))
}

const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'members-check-'))
const write = (p, s, mode) => { fs.mkdirSync(path.dirname(path.join(dir, p)), { recursive: true }); fs.writeFileSync(path.join(dir, p), s, { mode }) }
write('content/site.yaml', 'title: Harbour Notes\nbase_url: http://127.0.0.1\n')
// The members' add-on (populi init writes one like it).
write('content/addons/populi/addon.yaml', 'contract: 1\nrestricted: {dir: members}\npages:\n  - {role: signin, slug: signin}\n  - {role: signout, slug: signout}\n  - {role: manage, slug: account}\n  - {role: subscribe, slug: subscribe}\ndata: membership.yaml\n')
write('content/addons/populi/membership.yaml', 'levels:\n  - name: basic\n    label: Basic members\n  - name: vip\n    label: VIP\n    includes: [basic]\n    paid: yes\nmail:\n  types: [page]\n')
// A post to mail, and a sendmail that keeps the envelope sender it is
// given (bounce+<token>@...), so a bounce can be handed back to it.
write('content/pages/gold.md', '---\ntitle: Gold\npublished: true\naccess: [basic]\n---\n\nThe gold.\n')
write('sendmail', `#!/bin/sh\nwhile [ $# -gt 0 ]; do [ "$1" = -f ] && echo "$2" > '${path.join(dir, 'envelope')}'; shift; done\ncat > /dev/null\n`, 0o755)
write('members.key', 'sk_m\n', 0o600)
write('editors.key', 'sk_e\n', 0o600)
const members = await signet('snfmember', { 'ann@example.com': {}, 'bob@example.com': {}, 'dee@example.com': {} })
const editors = await signet('signetid', { boss: { role: 'publisher', members: 'admin' }, editor: { role: 'editor' } })
const port = await new Promise((resolve) => { const s = http.createServer(); s.listen(0, '127.0.0.1', () => { const p = s.address().port; s.close(() => resolve(p)) }) })
write('populi.yaml', `listen: 127.0.0.1:${port}
content: content
database: db/members.db
signet:
  validate_url: http://127.0.0.1:${members.address().port}/api/v1/validate
  api_key_file: members.key
  cookie: snfmember
  cache: 0s
admin:
  validate_url: http://127.0.0.1:${editors.address().port}/api/v1/validate
  api_key_file: editors.key
  cookie: signetid
  login: /auth/login
  cache: 0s
mail:
  from: "Harbour Notes <news@harbour.example>"
  sendmail: sendmail
  bounces: bounce@harbour.example
`)
const svc = spawn(path.resolve(bin), ['serve', '--config', path.join(dir, 'populi.yaml')], { stdio: ['ignore', 'ignore', 'pipe'] })
let log = ''
svc.stderr.on('data', (d) => (log += d))
const origin = `http://127.0.0.1:${port}`
for (let i = 0; i < 50; i++) {
  try { await fetch(origin + '/membership/api/me'); break } catch { await new Promise((r) => setTimeout(r, 100)) }
}

// Two members, through the member API; one asks to be deleted.
const api = (cookie, what, body) => fetch(`${origin}/membership/api/${what}`, {
  method: body ? 'POST' : 'GET',
  headers: { Cookie: 'snfmember=' + cookie, 'Content-Type': 'application/json' },
  body: body ? JSON.stringify(body) : undefined,
}).then((r) => r.json())
await api('ann@example.com', 'signup', { name: 'Ann Example', level: 'basic', mail: true })
await api('bob@example.com', 'signup', { name: 'Bob Leaving', level: 'vip' })
await api('bob@example.com', 'delete', { confirm: true })
// Dee chose the paid level and has not paid: she reads as another.
await api('dee@example.com', 'signup', { name: 'Dee Unpaid', level: 'vip' })

// Gold is published and mailed to Ann; her mail bounces.
const run = (args, env, input) => new Promise((resolve) => {
  const p = spawn(path.resolve(bin), args, { env: { ...process.env, ...env }, stdio: ['pipe', 'pipe', 'pipe'] })
  let out = ''
  p.stdout.on('data', (d) => (out += d))
  p.stderr.on('data', (d) => (out += d))
  p.on('close', (code) => resolve({ code, out }))
  p.stdin.end(input || '')
})
const cfg = ['--config', path.join(dir, 'populi.yaml')]
const pub = await run(['mail-publish', ...cfg], { SCRIBE_SLUG: 'gold', SCRIBE_TITLE: 'Gold', SCRIBE_URL: 'http://127.0.0.1/members/gold.html' })
want(pub.code === 0 && /queued 1, sent 1/.test(pub.out), 'mail-publish mails Gold to Ann: ' + pub.out.trim())
const envelope = fs.readFileSync(path.join(dir, 'envelope'), 'utf8').trim()
want(/^bounce\+[0-9a-f]{24}@harbour\.example$/.test(envelope), 'each message has its own bounce address: ' + envelope)
const bounce = await run(['bounce', '--rcpt', envelope, ...cfg], {},
  fs.readFileSync(new URL('../internal/members/testdata/bounces/opensmtpd-failed.eml', import.meta.url)))
want(bounce.code === 0, 'populi bounce takes the bounce: ' + bounce.out.trim())

const browser = await chromium.launch()
try {
  // An editor without the claim is refused.
  {
    const ctx = await browser.newContext()
    await ctx.addCookies([{ name: 'signetid', value: 'editor', url: origin }])
    const res = await (await ctx.newPage()).goto(`${origin}/membership/admin/`)
    want(res.status() === 403, 'an editor without members: admin is refused')
    await ctx.close()
  }

  const ctx = await browser.newContext({ viewport: { width: 1280, height: 900 } })
  await ctx.addCookies([{ name: 'signetid', value: 'boss', url: origin }])
  const page = await ctx.newPage()
  page.setDefaultTimeout(5000)
  page.on('pageerror', (e) => fail('script error: ' + e.message))
  // A refused request is logged by the browser too; the panel says it.
  page.on('console', (m) => { if (m.type() === 'error' && !m.text().startsWith('Failed to load resource')) fail('console: ' + m.text()) })
  page.on('dialog', (d) => d.accept())
  const status = page.locator('#status')
  const step = (name, fn) => fn().catch((e) => fail(`${name}: ${e.message.split('\n')[0]}`))
  const list = async () => {
    const res = await page.request.get(`${origin}/membership/admin/api/members`)
    return (await res.json()).members
  }

  await page.goto(`${origin}/membership/admin/`)
  await step('the list', async () => {
    await page.locator('#members tbody tr').first().waitFor()
    want((await page.locator('#title').innerText()) === 'Members of Harbour Notes', 'the title names the site')
    want((await page.locator('#who').innerText()).includes('boss@editors.test'), 'it names the administrator')
    want((await page.locator('#members tbody tr').count()) === 3, 'every member is listed')
    want(await page.locator('#waiting').isVisible(), 'the member who asked to be deleted is shown apart')
  })

  await step('the level read as', async () => {
    const dee = page.locator('tr[data-email="dee@example.com"]')
    want((await dee.locator('select').inputValue()) === 'vip', 'the Level column shows the level chosen')
    want((await dee.locator('.reads').innerText()) === 'Reads as no level', 'and, under it, the level she reads as when it differs')
    want((await dee.locator('td.pay').innerText()).trim() === 'Not paid', 'the Payment column says why')
    want((await page.locator('tr[data-email="ann@example.com"] .reads').count()) === 0, 'nothing more when they are the same')
  })

  await step('changing a level', async () => {
    await page.selectOption('tr[data-email="ann@example.com"] select', 'vip')
    await status.filter({ hasText: 'now at VIP' }).waitFor()
    const ann = (await list()).find((m) => m.email === 'ann@example.com')
    want(ann.grant === 'vip' && ann.reads === 'vip', 'a paid level given in the panel is a grant, and the member reads as it')
    const pay = page.locator('tr[data-email="ann@example.com"] td.pay')
    await pay.filter({ hasText: 'Given by' }).waitFor()
    want(/Given by boss@editors\.test/.test(await pay.innerText()), 'the Payment column says who gave it')
    want(!(await page.locator('#payments').isVisible()), 'no Payments section on a site that takes none')
  })

  await step('adding a member', async () => {
    await page.fill('#add-email', 'cara@example.com')
    await page.fill('#add-name', 'Cara New')
    await page.selectOption('#add-level', 'basic')
    await page.click('#add button[type=submit]')
    await status.filter({ hasText: 'cara@example.com is a member' }).waitFor()
    want((await list()).some((m) => m.email === 'cara@example.com' && m.level === 'basic'), 'a member added in the panel is in the database')
    await page.fill('#add-email', 'cara@example.com')
    await page.fill('#add-name', 'Cara Again')
    await page.click('#add button[type=submit]')
    await status.filter({ hasText: 'member already' }).waitFor()
    want(await status.evaluate((e) => e.classList.contains('error')), 'adding an address twice is refused, and said so')
  })

  await step('finding', async () => {
    await page.fill('#filter', 'cara')
    want((await page.locator('#members tbody tr').count()) === 1, 'the filter finds by name or address')
    await page.fill('#filter', '')
  })

  await step('asked to be deleted', async () => {
    await page.click('#waiting-list button:has-text("Locked in signet")')
    await status.filter({ hasText: 'marked deleted' }).waitFor()
    want((await list()).find((m) => m.email === 'bob@example.com').state === 'deleted', 'marking it locked records it deleted')
    want(!(await page.locator('#waiting').isVisible()), 'and it leaves the waiting list')
  })

  await step('the mail', async () => {
    await page.locator('#sent tbody tr').first().waitFor()
    const sent = await page.locator('#sent tbody tr').first().innerText()
    want(/Gold/.test(sent) && /ann@example\.com/.test(sent) && /Sent/.test(sent), 'the Mail section lists the message sent: ' + sent.replace(/\s+/g, ' '))
    const b = await page.locator('#bounces tbody tr').first().innerText()
    want(/ann@example\.com/.test(b) && /Bounced/.test(b) && /failed 5\.0\.0/.test(b), 'and the bounce: ' + b.replace(/\s+/g, ' '))
    const cell = page.locator('tr[data-email="ann@example.com"] td.mail')
    want(/bounced/.test(await cell.innerText()), "Ann's mail is shown bounced")
    await cell.locator('button', { hasText: 'Mail works again' }).click()
    await status.filter({ hasText: 'again' }).waitFor()
    want((await list()).find((m) => m.email === 'ann@example.com').mail_state === 'ok', 'mail works again, says the database')
    want(!(await cell.locator('button').count()), 'and the button is gone')
  })

  await step('removing', async () => {
    await page.click('tr[data-email="cara@example.com"] button:has-text("Remove")')
    await status.filter({ hasText: 'removed' }).waitFor()
    want(!(await list()).some((m) => m.email === 'cara@example.com'), 'a removed member is gone from the database')
  })

  // A phone's width, light and dark: no sideways scroll but the table's
  // own, and the text readable.
  for (const scheme of ['light', 'dark']) {
    await step(`${scheme}, on a phone`, async () => {
      const p = await (await browser.newContext({ viewport: { width: 360, height: 740 }, colorScheme: scheme,
        storageState: await ctx.storageState() })).newPage()
      await p.goto(`${origin}/membership/admin/`)
      await p.locator('#members tbody tr').first().waitFor()
      const wide = await p.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
      if (wide > 1) console.log('    too wide: ' + (await p.evaluate(() => [...document.querySelectorAll('body *')]
        .filter((e) => e.getBoundingClientRect().right > window.innerWidth + 1 && !e.closest('.scroll'))
        .slice(0, 5).map((e) => e.tagName + (e.id ? '#' + e.id : '') + ' ' + Math.round(e.getBoundingClientRect().right)).join(', '))))
      want(wide <= 1, `${scheme}: the page does not scroll sideways (${wide}px)`)
      const low = await p.evaluate(() => {
        const rgb = (c) => (c.match(/[\d.]+/g) || [0, 0, 0]).map(Number)
        const lum = ([r, g, b]) => [r, g, b].map((v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4 })
          .reduce((a, v, i) => a + v * [0.2126, 0.7152, 0.0722][i], 0)
        const bg = lum(rgb(getComputedStyle(document.body).backgroundColor))
        return [...document.querySelectorAll('h1, h2, p, td, th, label, button, li')].filter((e) => e.offsetParent && e.textContent.trim())
          .map((e) => { const f = lum(rgb(getComputedStyle(e).color)); return [e.textContent.trim().slice(0, 20), (Math.max(f, bg) + 0.05) / (Math.min(f, bg) + 0.05)] })
          .filter(([, r]) => r < 4.5).map(([t, r]) => `${t} ${r.toFixed(2)}`)
      })
      want(low.length === 0, `${scheme}: the text has 4.5:1 contrast${low.length ? ': ' + low.join('; ') : ''}`)
      await p.context().close()
    })
  }
  await ctx.close()
} finally {
  await browser.close()
  svc.kill()
  members.close()
  editors.close()
  fs.rmSync(dir, { recursive: true, force: true })
}
if (!/admin boss@editors.test: level ann@example.com to vip/.test(log)) fail('the log does not record who changed a level: ' + log.trim().split('\n').slice(-3).join(' | '))
else ok('the log records who changed what')

if (failures.length) {
  console.log(`admin-check: ${failures.length} failures`)
  process.exit(1)
}
console.log('admin-check: ok')
