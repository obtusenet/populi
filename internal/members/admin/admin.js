// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT
//
// The members' administration panel (populi(8)).  It asks
// api/members, relative to this page, and posts one change at a time to
// api/<change>.  Everything shown is set as text.
'use strict'

const $ = (id) => document.getElementById(id)
let data = null
let mail = null
let payments = null

function el(tag, attrs, kids) {
  const e = document.createElement(tag)
  for (const [k, v] of Object.entries(attrs || {})) {
    if (k === 'text') e.textContent = v
    else if (k === 'class') e.className = v
    else e.setAttribute(k, v)
  }
  for (const c of kids || []) e.append(c)
  return e
}

function say(text, bad) {
  $('status').textContent = text
  $('status').classList.toggle('error', !!bad)
}

function day(iso) {
  if (!iso) return ''
  const d = new Date(iso)
  return isNaN(d) ? '' : d.toLocaleDateString()
}

function levelLabel(name) {
  const l = data.levels.find((x) => x.name === name)
  return l ? l.label || l.name : name
}

async function call(what, body) {
  const res = await fetch('api/' + what, {
    method: body ? 'POST' : 'GET',
    credentials: 'same-origin',
    headers: body ? { 'Content-Type': 'application/json', Accept: 'application/json' } : { Accept: 'application/json' },
    body: body ? JSON.stringify(body) : undefined,
  })
  const out = await res.json().catch(() => ({}))
  if (res.status === 401) {
    location.reload() // to the editors' sign-in
    throw new Error('not signed in')
  }
  if (!res.ok) throw new Error(out.error || 'The service answered ' + res.status + '.')
  return out
}

// change posts one change and, done, loads the list again.
async function change(what, body, done) {
  try {
    await call(what, body)
    say(done)
    await load()
  } catch (e) {
    say(e.message, true)
  }
}

function levelSelect(current, id) {
  const sel = el('select', id ? { id } : {})
  for (const l of data.levels) {
    const o = el('option', { value: l.name, text: (l.label || l.name) + (l.paid ? ' (paid)' : '') })
    if (l.name === current) o.selected = true
    sel.append(o)
  }
  if (current && !data.levels.some((l) => l.name === current)) {
    const o = el('option', { value: current, text: current + ' (not a level any more)' })
    o.selected = true
    sel.append(o)
  }
  return sel
}

const STATES = { active: 'Member', deleting: 'Asked to be deleted', deleted: 'Deleted' }
const LICENSES = { accepted: 'Accepted', declined: 'Declined', old: 'An earlier one', '': 'Not yet' }
const MAIL_STATES = { bounced: 'bounced', complained: 'reported as spam' }
const SENT_STATES = { queued: 'To send again', sending: 'Sending', sent: 'Sent', failed: 'Failed' }
const KINDS = { hard: 'Bounced', soft: 'Bounced, for now', complaint: 'Reported as spam' }

function when(iso) {
  if (!iso) return ''
  const d = new Date(iso)
  return isNaN(d) ? '' : d.toLocaleString()
}

// mailCell is the Mail column: on or off, and what the mail system
// says of the address, with a way to say it works again.
function mailCell(m) {
  const kids = [m.mail ? 'On' : 'Off']
  if (m.mail_state && m.mail_state !== 'ok') {
    kids.push(el('span', { class: 'missing', text: ', ' + (MAIL_STATES[m.mail_state] || m.mail_state) }))
    if (m.mail_state_at) kids.push(' ' + day(m.mail_state_at))
    const again = el('button', { type: 'button', text: 'Mail works again' })
    again.addEventListener('click', () => {
      if (!confirm(`Send mail to ${m.email} again? Do so when they say the address works now.`)) return
      change('mail-ok', { email: m.email }, `Mail goes to ${m.email} again.`)
    })
    kids.push(again)
  }
  return el('td', { class: 'mail' }, kids)
}

// payCell is the Payment column: a level given by an administrator,
// what the provider says of the member's subscription (a link to the
// customer there), or a paid level chosen and not paid for.
function payCell(m) {
  const kids = []
  const line = (...parts) => kids.push(el('div', {}, parts))
  if (m.grant) line(`Given by ${m.grant_by}, ${day(m.grant_at)}`)
  const p = m.payment
  if (p && p.level && ['active', 'trialing', 'past_due'].includes(p.status)) {
    if (p.status === 'past_due') line(el('span', { class: 'missing', text: `${levelLabel(p.level)}: payment failed` }), `, paid to ${day(p.paid_through)}`)
    else if (p.ends) line(`${levelLabel(p.level)}: cancelled, ends ${day(p.ends)}`)
    else line(`${levelLabel(p.level)}: renews ${day(p.paid_through)}`)
  } else if (p && p.status) {
    line(`Ended (${p.status})`)
  }
  const chose = data.levels.find((l) => l.name === m.level)
  if (!m.grant && chose && chose.paid && m.reads !== m.level) {
    line(el('span', { class: 'missing', text: 'Not paid' }))
  }
  if (m.payment_url) line(el('a', { href: m.payment_url, target: '_blank', rel: 'noopener noreferrer', text: 'At ' + data.payments }))
  return el('td', { class: 'pay' }, kids)
}

function renderPayments() {
  $('payments').hidden = !data.payments
  if (!payments || !data.payments) return
  $('payments-how').textContent = `What ${payments.provider} said, newest first: each event names a customer, whose subscription populi then read again.`
  $('pay-events').tBodies[0].replaceChildren(
    ...(payments.events.length
      ? payments.events.map((e) =>
          el('tr', {}, [
            el('td', { text: when(e.at) }),
            el('td', { class: 'address', text: e.email || '' }),
            el('td', { text: e.type }),
            el('td', { class: 'why', text: e.detail }),
          ])
        )
      : [emptyRow(4, 'None yet.')])
  )
}

function emptyRow(cols, text) {
  return el('tr', { class: 'empty' }, [el('td', { colspan: String(cols), text })])
}

function renderMail() {
  if (!mail) return
  $('mail-how').textContent = mail.provider ? 'Sent through ' + mail.provider + '. The latest messages, newest first.' : 'No mail is sent.'
  $('sent').tBodies[0].replaceChildren(
    ...(mail.messages.length
      ? mail.messages.map((m) =>
          el('tr', {}, [
            el('td', { text: m.title || m.slug }),
            el('td', { class: 'address', text: m.email }),
            el('td', { text: (SENT_STATES[m.state] || m.state) + (m.attempts > 1 ? ` (${m.attempts} tries)` : '') }),
            el('td', { text: when(m.queued) }),
            el('td', { text: when(m.sent) }),
            el('td', { class: 'why', text: m.error || '' }),
          ])
        )
      : [emptyRow(6, 'Nothing is sent yet.')])
  )
  $('bounces').tBodies[0].replaceChildren(
    ...(mail.bounces.length
      ? mail.bounces.map((b) =>
          el('tr', {}, [
            el('td', { text: when(b.at) }),
            el('td', { class: 'address', text: b.email }),
            el('td', { text: KINDS[b.kind] || b.kind }),
            el('td', { text: b.source }),
            el('td', { class: 'why', text: b.detail }),
          ])
        )
      : [emptyRow(5, 'None.')])
  )
}

// levelCell is the Level column: the level chosen or given, which the
// select changes, and, when the member reads as another (a payment
// lapsed, or a grace after a failed renewal), the level they read as.
function levelCell(m, shown, select) {
  const kids = m.state === 'active' ? [select] : [levelLabel(shown)]
  if (m.state === 'active' && m.reads !== shown) {
    kids.push(el('div', { class: 'reads', text: `Reads as ${m.reads ? levelLabel(m.reads) : 'no level'}` }))
  }
  return el('td', {}, kids)
}

function row(m) {
  // A paid level the administrator gave is the one shown (and changed).
  const shown = m.grant || m.level
  const level = levelSelect(shown)
  level.setAttribute('aria-label', 'Level of ' + m.email)
  level.addEventListener('change', () => {
    const paid = data.levels.some((l) => l.name === level.value && l.paid)
    const ask = paid
      ? `Give ${m.email} ${levelLabel(level.value)} without payment? It stays theirs until the level is set again${m.payment_url ? '; their subscription, if any, is not changed' : ''}.`
      : `Make ${m.email} a member of ${levelLabel(level.value)}?`
    if (!confirm(ask)) {
      level.value = shown
      return
    }
    change('level', { email: m.email, level: level.value }, `${m.email} is now at ${levelLabel(level.value)}.`)
  })
  const remove = el('button', { type: 'button', class: 'danger', text: 'Remove…' })
  remove.addEventListener('click', () => {
    if (!confirm(`Remove ${m.email}'s record? Their signet account stays; they can sign up again.`)) return
    change('remove', { email: m.email, confirm: true }, `${m.email} is removed.`)
  })
  return el('tr', { 'data-email': m.email }, [
    el('td', { text: m.name }),
    el('td', { class: 'address', text: m.email }),
    levelCell(m, shown, level),
    payCell(m),
    el('td', { text: STATES[m.state] || m.state }),
    el('td', { text: day(m.since) }),
    el('td', { text: day(m.last_seen) }),
    mailCell(m),
    el('td', { class: 'license', text: LICENSES[m.license] ?? m.license }),
    el('td', {}, [remove]),
  ])
}

function render() {
  $('title').textContent = 'Members of ' + data.site
  document.title = 'Members · ' + data.site
  $('who').textContent = 'Signed in as ' + data.admin
  for (const c of document.querySelectorAll('#license-col, td.license')) c.hidden = !data.license
  const anyPay = !!data.payments || data.members.some((m) => m.grant)

  const waiting = data.members.filter((m) => m.state === 'deleting')
  $('waiting').hidden = waiting.length === 0
  $('waiting-list').replaceChildren(
    ...waiting.map((m) => {
      const locked = el('button', { type: 'button', text: 'Locked in signet' })
      locked.addEventListener('click', () => change('locked', { email: m.email }, `${m.email} is marked deleted.`))
      const restore = el('button', { type: 'button', text: 'Restore' })
      restore.addEventListener('click', () => {
        if (confirm(`Make ${m.email} a member again?`)) change('restore', { email: m.email }, `${m.email} is a member again.`)
      })
      return el('li', {}, [el('strong', { text: m.email }), ` (${m.name}), asked on ${day(m.delete_asked)}`, locked, restore])
    })
  )

  const q = $('filter').value.trim().toLowerCase()
  const shown = data.members.filter((m) => !q || m.email.includes(q) || m.name.toLowerCase().includes(q))
  $('members').tBodies[0].replaceChildren(...shown.map(row))
  for (const c of document.querySelectorAll('td.license')) c.hidden = !data.license
  for (const c of document.querySelectorAll('#pay-col, td.pay')) c.hidden = !anyPay
  $('count').textContent = `${shown.length} of ${data.members.length} member${data.members.length === 1 ? '' : 's'}`

  const add = $('add-level')
  add.replaceChildren(...levelSelect('').children)
}

async function load() {
  data = await call('members')
  render()
  mail = await call('mail')
  renderMail()
  if (data.payments) {
    payments = await call('payments')
    renderPayments()
  } else {
    renderPayments()
  }
}

$('filter').addEventListener('input', () => data && render())
$('add').addEventListener('submit', (ev) => {
  ev.preventDefault()
  const email = $('add-email').value.trim()
  change('add', { email, name: $('add-name').value, level: $('add-level').value }, `${email} is a member.`).then(() => {
    if (!$('status').classList.contains('error')) $('add').reset()
  })
})
load().catch((e) => say(e.message, true))
