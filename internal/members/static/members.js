// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT
//
// Membership (populi-setup(7)).  On the pages the add-on names
// (addons/populi/addon.yaml, pages), this asks the member service who is
// signed in and offers what the page is for: to sign in or become a
// member, to sign out, to manage the membership, to say why a page did
// not open, or to answer the license.  The pages are built by scribe in
// the site's theme; without this script their text and links still
// work.
//
// The service serves it, at <service>/members.js; the add-on's template
// populi/head loads it on every page of a site with the add-on:
//
//   <script src="/membership/members.js" defer data-service="/membership"
//     data-signet="/account" data-signin="/signin.html" ...></script>
//
// and its template populi/box puts <div class="membership"
// id="membership"> after the text of one of its pages, which this
// fills: what is in it (links, for a reader without JavaScript) is
// replaced once the member service answers (the box is then marked
// data-filled), and kept when it does not.  data-register is signet's
// page for creating an account, or empty when readers may not
// (membership.yaml register); without it, signet's /register.  It speaks
// only to the site's own host, and writes no HTML it is given: every
// word on the page is set as text.
//
// On a site that takes payments (populi(8), PAYMENT), a paid level is
// paid for on the provider's page, which sends the member back to the
// manage page with ?paid=<session>; the script then asks the service
// to check the payment, and opens the level.  A subscription is changed
// or cancelled on the provider's page (Manage payment).
(function () {
  'use strict'
  var me = document.currentScript
  if (!me) return
  var cfg = me.dataset
  var api = (cfg.service || '/membership').replace(/\/$/, '') + '/api/'
  var signet = (cfg.signet || '/account').replace(/\/$/, '')
  var register = cfg.register === undefined ? signet + '/register' : cfg.register

  // A page address of this site, or ''.  A referrer from the query is
  // only ever followed when it is one.
  function localPath(p) {
    if (typeof p !== 'string' || p.charAt(0) !== '/' || p.charAt(1) === '/' || p.charAt(1) === '\\') return ''
    try {
      var u = new URL(p, location.origin)
      return u.origin === location.origin ? u.pathname + u.search + u.hash : ''
    } catch (e) {
      return ''
    }
  }
  var referrer = localPath(new URLSearchParams(location.search).get('referrer') || '')

  // --- building the page --------------------------------------------------

  function el(tag, attrs, kids) {
    var e = document.createElement(tag)
    for (var k in attrs || {}) {
      if (k === 'text') e.textContent = attrs[k]
      else if (k === 'class') e.className = attrs[k]
      else e.setAttribute(k, attrs[k])
    }
    ;(kids || []).forEach(function (c) {
      e.append(c)
    })
    return e
  }
  function p(text, kids) {
    return el('p', { text: text }, kids)
  }
  function link(text, href) {
    return el('a', { href: href, text: text })
  }
  function button(text, onclick, kind) {
    var b = el('button', { type: 'button', text: text, class: 'membership-button' + (kind ? ' ' + kind : '') })
    b.addEventListener('click', onclick)
    return b
  }
  // A line for news and errors, read out when it changes.
  function status() {
    return el('p', { class: 'membership-status', role: 'status', 'aria-live': 'polite' })
  }
  function say(line, text, bad) {
    line.textContent = text
    line.classList.toggle('membership-error', !!bad)
  }

  // --- the member service ---------------------------------------------------

  function get(path) {
    return fetch(api + path, { credentials: 'same-origin', headers: { Accept: 'application/json' } }).then(answer)
  }
  function post(path, body) {
    return fetch(api + path, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: JSON.stringify(body),
    }).then(answer)
  }
  function answer(res) {
    return res
      .json()
      .catch(function () {
        return {}
      })
      .then(function (data) {
        if (!res.ok) {
          var err = new Error(data.error || 'The member service answered ' + res.status + '.')
          err.status = res.status
          throw err
        }
        return data
      })
  }
  var notAnswering = 'The member service is not answering. Try again in a little while.'

  function levelLabel(info, name) {
    for (var i = 0; i < info.levels.length; i++) if (info.levels[i].name === name) return info.levels[i].label || name
    return name
  }
  function levelOf(info, name) {
    for (var i = 0; i < info.levels.length; i++) if (info.levels[i].name === name) return info.levels[i]
    return null
  }
  function isPaid(info, name) {
    var l = levelOf(info, name)
    return !!(l && l.paid)
  }
  function day(stamp) {
    var d = stamp ? new Date(stamp) : null
    return d && !isNaN(d) ? d.toLocaleDateString(document.documentElement.lang || undefined) : ''
  }

  // --- payment ------------------------------------------------------------------

  // The paid levels' prices, asked once a page: {level: price}.
  var priceList = null
  function prices() {
    if (!priceList) {
      priceList = get('prices').then(function (data) {
        var out = {}
        ;(data.prices || []).forEach(function (pr) {
          out[pr.level] = pr
        })
        return out
      })
    }
    return priceList
  }
  // A level's description, the payment provider's, tied to the control
  // that chooses it so that it is read out with it; null when none.  A
  // block of its own (tag), under the level's name and price.
  function describe(pr, control, id, tag) {
    if (!pr || !pr.description) return null
    control.setAttribute('aria-describedby', id)
    return el(tag, { class: 'membership-description', id: id, text: pr.description })
  }
  // A price as the reader's language writes it: "$2.00 a month".  The
  // amount is in the currency's smallest unit.
  function money(pr) {
    var text
    try {
      var f = new Intl.NumberFormat(document.documentElement.lang || undefined, { style: 'currency', currency: String(pr.currency).toUpperCase() })
      text = f.format(pr.amount / Math.pow(10, f.resolvedOptions().maximumFractionDigits))
    } catch (e) {
      text = pr.amount + ' ' + pr.currency
    }
    return text + (pr.interval ? ' a ' + pr.interval : '')
  }
  // A subscription that gives its level now (past due: the payment is
  // being tried again).
  function paying(m) {
    var pay = m.payment
    return !!(pay && pay.level && (pay.status === 'active' || pay.status === 'trialing' || pay.status === 'past_due'))
  }
  // Off to the provider's page to pay for a level; a member who has a
  // subscription changes it on the provider's management page instead.
  function payFor(level, line) {
    say(line, 'Going to the payment page…')
    return post('pay', { level: level })
      .then(function (data) {
        location.assign(data.url)
      })
      .catch(function (e) {
        if (e.status === 409) return managePayment(line)
        say(line, e.status ? e.message : notAnswering, true)
        throw e
      })
  }
  function managePayment(line) {
    say(line, 'Going to the payment page…')
    return post('pay/portal', {})
      .then(function (data) {
        location.assign(data.url)
      })
      .catch(function (e) {
        say(line, e.status ? e.message : notAnswering, true)
        throw e
      })
  }

  function signInURL(back) {
    return signet + '/login?referrer=' + encodeURIComponent(back)
  }
  // Back to the sign-in page after signing in at signet, with where the
  // reader was going, to finish becoming a member if they are not one.
  function backToSignin() {
    return (cfg.signin || '/') + (referrer ? '?referrer=' + encodeURIComponent(referrer) : '')
  }
  function onward() {
    return referrer || cfg.manage || '/'
  }

  // --- the pages --------------------------------------------------------------

  // signin: sign in, or create an account; once signed in, become a
  // member.
  function signinPage(box, info) {
    if (!info.signed_in) {
      if (!register) {
        box.append(
          p('Members sign in with their email address and password.'),
          el('p', { class: 'membership-actions' }, [link('Sign in', signInURL(backToSignin()))]),
          p('Accounts are made by the site’s administrator: ask for one. Then sign in, and come back here to choose your membership.')
        )
        return
      }
      box.append(
        p('Members sign in with their email address and password.'),
        el('p', { class: 'membership-actions' }, [
          link('Sign in', signInURL(backToSignin())),
          ' ',
          link('Create an account', register),
        ]),
        p('A new account is sent a link by mail to finish it. Then sign in, and come back here to choose your membership.')
      )
      return
    }
    var m = info.member
    if (m && m.state !== 'active') {
      box.append(p('This account (' + info.email + ') has asked to be deleted, so it is no longer a member.'))
      return
    }
    if (m) {
      box.append(
        p('You are signed in as ' + info.email + (m.level ? ', a member at the ' + levelLabel(info, m.level) + ' level.' : ', a member.')),
        unpaidNote(info, m) || '',
        el('p', { class: 'membership-actions' }, [link(referrer ? 'Go on to the page' : 'Your membership', onward())])
      )
      return
    }
    signupForm(box, info)
  }

  function signupForm(box, info) {
    var line = status()
    var form = el('form', { class: 'membership-form', novalidate: '' })
    var name = el('input', { type: 'text', id: 'membership-name', name: 'name', autocomplete: 'name', required: '', maxlength: '100' })
    form.append(
      p('You are signed in as ' + info.email + '. To become a member, give your name and choose a level.'),
      el('p', {}, [el('label', { for: 'membership-name', text: 'Your name' }), name])
    )
    var levels = el('fieldset', {}, [el('legend', { text: 'Level' })])
    var submit = el('button', { type: 'submit', class: 'membership-button primary', text: 'Become a member' })
    info.levels.forEach(function (l, i) {
      var id = 'membership-level-' + i
      var r = el('input', { type: 'radio', name: 'level', id: id, value: l.name })
      if (i === 0) r.checked = true
      var label = el('label', { for: id, text: (l.label || l.name) + (l.paid ? ' (paid)' : '') })
      r.addEventListener('change', function () {
        submit.textContent = l.paid && info.payments ? 'Become a member and pay' : 'Become a member'
      })
      if (i === 0 && l.paid && info.payments) submit.textContent = 'Become a member and pay'
      var row = el('p', {}, [r, label])
      levels.append(row)
      if (l.paid && info.payments) {
        prices()
          .then(function (ps) {
            label.textContent = (l.label || l.name) + (ps[l.name] ? ', ' + money(ps[l.name]) : ' (paid)')
            // In a p, a span after a line break: a theme may make it a block.
            var d = describe(ps[l.name], r, id + '-description', 'span')
            if (d) row.append(el('br'), d)
          })
          .catch(function () {})
      }
    })
    form.append(levels)
    var accept = null
    if (info.license) {
      accept = el('input', { type: 'checkbox', id: 'membership-license', required: '' })
      form.append(
        el('p', {}, [
          accept,
          el('label', { for: 'membership-license' }, ['I have read and accept the ', link('license', info.license.url)]),
        ])
      )
    }
    var mail = el('input', { type: 'checkbox', id: 'membership-mail' })
    form.append(
      el('p', {}, [mail, el('label', { for: 'membership-mail', text: 'Mail me when the site publishes something I can read' })]),
      el('p', {}, [submit]),
      line
    )
    form.addEventListener('submit', function (ev) {
      ev.preventDefault()
      if (!name.value.trim()) return say(line, 'Give your name.', true)
      if (accept && !accept.checked) return say(line, 'Accept the license to become a member.', true)
      var chosen = form.querySelector('input[name=level]:checked')
      say(line, 'Joining…')
      post('signup', {
        name: name.value,
        level: chosen ? chosen.value : '',
        license: info.license ? info.license.version : '',
        mail: mail.checked,
      })
        .then(function (data) {
          if (!data.pay) return location.assign(onward())
          // A paid level: a member now, the level once paid.
          return payFor(chosen.value, line).catch(function () {
            line.append(' ', link('Your membership', cfg.manage || '/'))
          })
        })
        .catch(function (e) {
          say(line, e.status ? e.message : notAnswering, true)
        })
    })
    box.append(form)
  }

  // signout: sign out of signet.
  function signoutPage(box, info) {
    var line = status()
    if (!info.signed_in) {
      box.append(p('You are signed out.'), el('p', {}, [link('Sign in', cfg.signin || signInURL('/'))]))
      return
    }
    box.append(
      p('You are signed in as ' + info.email + '.'),
      el('p', {}, [
        button(
          'Sign out',
          function (ev) {
            ev.target.disabled = true
            fetch(signet + '/logout', { method: 'POST', credentials: 'same-origin', headers: { Accept: 'application/json' } })
              .then(function (res) {
                if (!res.ok) throw new Error()
                box.replaceChildren(p('You are signed out.'), el('p', {}, [link('Sign in again', cfg.signin || '/')]))
              })
              .catch(function () {
                ev.target.disabled = false
                say(line, 'Signing out did not work. Try again in a little while.', true)
              })
          },
          'primary'
        ),
      ]),
      line
    )
  }

  // A member who chose a paid level and has not paid for it: a line
  // saying so, or null.
  function unpaidNote(info, m) {
    if (!info.payments || !m.chosen || m.chosen === m.level || !isPaid(info, m.chosen) || paying(m) || m.granted) return null
    return p('You chose the ' + levelLabel(info, m.chosen) + ' level, which opens once it is paid for.', [' ', link('Pay for it', cfg.manage || '/')])
  }

  // The member's paid level: what they pay for and until when, or what
  // they may pay for.
  function paymentSection(info, m) {
    var sec = el('section', { class: 'membership-payment' }, [el('h2', { text: 'Payment' })])
    var line = status()
    var pay = m.payment
    if (m.granted) {
      sec.append(p('Your level, ' + levelLabel(info, m.level) + ', was given to you by the site’s administrator.'))
    }
    if (paying(m)) {
      var what = levelLabel(info, pay.level)
      if (pay.status === 'past_due') {
        sec.append(p('The last payment for the ' + what + ' level did not go through. Update your card to keep the level.'))
      } else if (pay.ends) {
        sec.append(p('You have cancelled the ' + what + ' level. It stays yours until ' + day(pay.ends) + '.'))
      } else {
        sec.append(p('You pay for the ' + what + ' level. It renews on ' + day(pay.paid_through) + '.'))
      }
    } else if (!m.granted) {
      if (pay && pay.status) sec.append(p('Your paid level has ended.'))
      var paid = info.levels.filter(function (l) {
        return l.paid
      })
      // The level they chose first.
      paid.sort(function (a, b) {
        return (b.name === m.chosen) - (a.name === m.chosen)
      })
      var list = el('ul', { class: 'membership-prices' })
      sec.append(p(m.chosen && isPaid(info, m.chosen) ? 'You chose the ' + levelLabel(info, m.chosen) + ' level, which opens once it is paid for.' : 'These levels are paid for by the month:'), list)
      prices()
        .then(function (ps) {
          paid.forEach(function (l) {
            var pr = ps[l.name]
            if (!pr) return
            var b = button(
              'Pay for ' + (l.label || l.name),
              function () {
                b.disabled = true
                payFor(l.name, line).catch(function () {
                  b.disabled = false
                })
              },
              l.name === m.chosen ? 'primary' : ''
            )
            var what = el('div', { class: 'membership-price' }, [(l.label || l.name) + ', ' + money(pr)])
            var d = describe(pr, b, 'membership-price-' + l.name + '-description', 'div')
            if (d) what.append(d)
            list.append(el('li', {}, [what, b]))
          })
          if (!list.childNodes.length) list.replaceWith(p('No level can be paid for just now.'))
        })
        .catch(function (e) {
          say(line, e.status ? e.message : notAnswering, true)
        })
    }
    if (pay) {
      var manage = button('Manage payment', function () {
        manage.disabled = true
        managePayment(line).catch(function () {
          manage.disabled = false
        })
      })
      sec.append(
        el('p', { class: 'membership-actions' }, [manage]),
        p('Change your level or your card, see your payments, or cancel, on the payment provider’s page.')
      )
    }
    sec.append(line)
    return sec
  }

  // Back from the provider's page: have the service check the payment,
  // then show the page again with what it said.
  function paidReturn(box, info, session) {
    var q = new URLSearchParams(location.search)
    q.delete('paid')
    history.replaceState(null, '', location.pathname + (q.toString() ? '?' + q : '') + location.hash)
    box.replaceChildren(p('Checking your payment…'))
    var notice
    return post('pay/done', { session: session })
      .then(function (data) {
        notice = data.level ? 'Thank you. You are now a member at the ' + levelLabel(info, data.level) + ' level.' : 'Thank you. Your payment is recorded.'
      })
      .catch(function (e) {
        notice = e.status === 409 ? 'The payment is not complete yet. If you paid, your level opens within a few minutes.' : e.status ? e.message : notAnswering
      })
      .then(function () {
        return get('me')
      })
      .then(function (now) {
        box.replaceChildren()
        managePage(box, now, notice)
      })
      .catch(function () {
        box.replaceChildren(p(notice || notAnswering), p(notAnswering))
      })
  }

  // manage: the member's own page.
  function managePage(box, info, notice) {
    var session = new URLSearchParams(location.search).get('paid')
    if (session && info.signed_in && info.payments) return paidReturn(box, info, session)
    if (notice) box.append(el('p', { class: 'membership-status', role: 'status', text: notice }))
    if (!info.signed_in) {
      box.append(p('Sign in to see your membership.'), el('p', {}, [link('Sign in', signInURL(location.pathname))]))
      return
    }
    var m = info.member
    if (!m) {
      box.append(
        p('You are signed in as ' + info.email + ', and not a member yet.'),
        el('p', {}, [link('Become a member', cfg.signin || '/')])
      )
      return
    }
    if (m.state !== 'active') {
      box.append(p('This account (' + info.email + ') has asked to be deleted. It reads nothing and gets no mail.'))
      return
    }
    box.append(
      el('dl', { class: 'membership-facts' }, [
        el('dt', { text: 'Name' }), el('dd', { text: m.name }),
        el('dt', { text: 'Email' }), el('dd', { text: info.email }),
        el('dt', { text: 'Level' }), el('dd', { text: m.level ? levelLabel(info, m.level) : 'None yet' }),
        el('dt', { text: 'Member since' }),
        el('dd', { text: day(m.since) }),
      ])
    )
    var anyPaid = info.levels.some(function (l) {
      return l.paid
    })
    if ((info.payments && anyPaid) || m.payment || m.granted) box.append(paymentSection(info, m))
    if (info.license) {
      box.append(
        el('h2', { text: 'License' }),
        m.license
          ? p('You have accepted the license as it is now.', [' ', link('Read it', info.license.url)])
          : p(m.license_declined ? 'You declined the license, so the members’ pages are closed to you. ' : 'The license has changed since you accepted it, and the members’ pages are closed to you until you accept it again. ', [link('Read and answer it', info.license.url)])
      )
    }
    var mailLine = status()
    var mail = el('input', { type: 'checkbox', id: 'membership-mail' })
    mail.checked = !!m.mail
    mail.addEventListener('change', function () {
      mail.disabled = true
      post('mail', { on: mail.checked })
        .then(function () {
          say(mailLine, mail.checked ? 'You will be mailed when the site publishes.' : 'No more mail.')
        })
        .catch(function (e) {
          mail.checked = !mail.checked
          say(mailLine, e.status ? e.message : notAnswering, true)
        })
        .then(function () {
          mail.disabled = false
        })
    })
    // The mail system said the address does not take the mail (it
    // bounced, or the mail was reported as spam): none is sent until
    // the member says it works again.
    var stopped = null
    if (m.mail_state && m.mail_state !== 'ok') {
      var stoppedAt = m.mail_state_at ? new Date(m.mail_state_at) : null
      var on = stoppedAt && !isNaN(stoppedAt) ? ' on ' + stoppedAt.toLocaleDateString(document.documentElement.lang || undefined) : ''
      var why = m.mail_state === 'complained' ? 'was reported as spam' : 'could not be delivered to ' + info.email
      var again = button('Send me mail again', function () {
        again.disabled = true
        post('mail', { on: true })
          .then(function () {
            mail.checked = true
            stopped.replaceChildren('Mail will go to ' + info.email + ' again.')
          })
          .catch(function (e) {
            again.disabled = false
            say(mailLine, e.status ? e.message : notAnswering, true)
          })
      })
      stopped = el('p', { class: 'membership-mail-stopped' }, [
        'The site’s mail ' + why + on + ', so none is sent. When the address works again: ',
        again,
      ])
    }
    box.append(
      el('h2', { text: 'Mail' }),
      el('p', {}, [mail, el('label', { for: 'membership-mail', text: 'Mail me when the site publishes something I can read' })]),
      stopped || '',
      mailLine,
      el('h2', { text: 'Your account' }),
      el('p', { class: 'membership-actions' }, [
        link('Change your password', signet + '/account'),
        ' ',
        link('Sign out', cfg.signout || signet + '/logout'),
      ])
    )
    // The add-ons' sections (populi-setup(7), ADD-ONS).
    var addons = el('div', { class: 'membership-addons', id: 'membership-addons' })
    box.append(addons)
    ;(info.addons || []).forEach(function (a, i) {
      addonSection(addons, a, i)
    })
    var delLine = status()
    var confirmBox = el('p', { hidden: '' })
    confirmBox.append(
      'Your account will be closed: you will read nothing more and get no mail. This cannot be undone here. ',
      button(
        'Yes, delete my account',
        function (ev) {
          ev.target.disabled = true
          post('delete', { confirm: true })
            .then(function () {
              box.replaceChildren(p('Your account is closed, and will be deleted. Thank you for having been a member.'))
            })
            .catch(function (e) {
              ev.target.disabled = false
              say(delLine, e.status ? e.message : notAnswering, true)
            })
        },
        'danger'
      )
    )
    box.append(
      el('h2', { text: 'Leaving' }),
      el('p', {}, [
        button('Delete my account…', function (ev) {
          ev.target.hidden = true
          confirmBox.hidden = false
        }),
      ]),
      confirmBox,
      delLine
    )
  }

  // An add-on's section: its settings, as it gives them, each saved as
  // it changes.  It answers GET <settings> with
  //   {"title": "...", "note": "...", "settings": [{"key", "label",
  //    "type": "boolean" | "choice" | "text", "value", "choices":
  //    [{"value", "label"}], "max"}]}
  // and takes POST <settings> {"key", "value"}.  An add-on that answers
  // 401, 403 or 404 is not for this member, and its section is left
  // out.
  function addonSection(parent, addon, n) {
    var where = localPath(addon.settings)
    if (!where) return
    var id = 'membership-addon-' + n
    var sec = el('section', { class: 'membership-addon', 'aria-labelledby': id }, [el('h2', { id: id, text: addon.label || addon.name })])
    var line = status()
    parent.append(sec)
    function save(key, value, after) {
      return fetch(where, {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
        body: JSON.stringify({ key: key, value: value }),
      })
        .then(answer)
        .then(function () {
          say(line, 'Saved.')
          if (after) after(true)
        })
        .catch(function (e) {
          say(line, e.status ? e.message : (addon.label || addon.name) + ' is not answering. Try again in a little while.', true)
          if (after) after(false)
        })
    }
    fetch(where, { credentials: 'same-origin', headers: { Accept: 'application/json' } })
      .then(answer)
      .then(function (data) {
        if (data.title) sec.firstChild.textContent = data.title
        if (data.note) sec.append(p(String(data.note)))
        ;(Array.isArray(data.settings) ? data.settings : []).forEach(function (st, j) {
          var fid = id + '-' + j
          var label = el('label', { for: fid, text: String(st.label || st.key) })
          if (st.type === 'boolean') {
            var box = el('input', { type: 'checkbox', id: fid })
            box.checked = !!st.value
            box.addEventListener('change', function () {
              box.disabled = true
              save(st.key, box.checked, function (ok) {
                if (!ok) box.checked = !box.checked
                box.disabled = false
              })
            })
            sec.append(el('p', {}, [box, label]))
          } else if (st.type === 'choice') {
            var sel = el('select', { id: fid })
            ;(st.choices || []).forEach(function (c) {
              var o = el('option', { value: String(c.value), text: String(c.label || c.value) })
              if (c.value === st.value) o.selected = true
              sel.append(o)
            })
            var was = sel.value
            sel.addEventListener('change', function () {
              save(st.key, sel.value, function (ok) {
                if (ok) was = sel.value
                else sel.value = was
              })
            })
            sec.append(el('p', {}, [label, ' ', sel]))
          } else if (st.type === 'text') {
            var input = el('input', { type: 'text', id: fid, maxlength: String(st.max || 200) })
            input.value = st.value == null ? '' : String(st.value)
            var b = button('Save', function () {
              save(st.key, input.value)
            })
            sec.append(el('p', { class: 'membership-text-setting' }, [label, input, ' ', b]))
          }
        })
        sec.append(line)
      })
      .catch(function (e) {
        if (e.status === 401 || e.status === 403 || e.status === 404) sec.remove()
        else sec.append(p((addon.label || addon.name) + ' cannot be reached now.'))
      })
  }

  // subscribe: where the web server sends a reader a page did not open
  // for; say why, and what to do.
  function subscribePage(box, info) {
    var back = referrer || location.pathname
    if (!info.signed_in) {
      box.append(
        p('The page you asked for is for members.'),
        el('p', { class: 'membership-actions' }, [link('Sign in', signInURL(backToSignin())), ' ', link('Become a member', cfg.signin || '/')])
      )
      return
    }
    var m = info.member
    if (!m) {
      box.append(p('The page you asked for is for members, and ' + info.email + ' is not one yet.'), el('p', {}, [link('Become a member', backToSignin())]))
    } else if (m.state !== 'active') {
      box.append(p('This account has asked to be deleted, so it reads no members’ pages.'))
    } else if (info.license && !m.license) {
      box.append(p('The members’ pages open again once you accept the license as it is now.'), el('p', {}, [link('Read and answer it', info.license.url + '?referrer=' + encodeURIComponent(back))]))
    } else if (unpaidNote(info, m)) {
      box.append(p('The page you asked for may be in the level you chose.'), unpaidNote(info, m))
    } else {
      box.append(
        p((m.level ? 'Your membership, at the ' + levelLabel(info, m.level) + ' level, does not include' : 'Your membership does not include') + ' the page you asked for.' + (info.payments && !paying(m) ? ' A paid level may: see your membership.' : '')),
        el('p', {}, [link('Your membership', cfg.manage || '/')])
      )
    }
  }

  // license: let a member answer it.
  function licensePage(box, info) {
    if (!info.license) return
    if (!info.signed_in) return
    var m = info.member
    if (!m) {
      box.append(p('You accept the license when you become a member.'), el('p', {}, [link('Become a member', cfg.signin || '/')]))
      return
    }
    if (m.state !== 'active') return
    var line = status()
    function answerIt(accept) {
      return function () {
        post('license', { version: info.license.version, accept: accept })
          .then(function () {
            if (accept && referrer) return location.assign(referrer)
            box.replaceChildren(p(accept ? 'You have accepted the license.' : 'You have declined the license. The members’ pages are closed to you until you accept it.'))
          })
          .catch(function (e) {
            say(line, e.status === 409 ? 'The license has changed since this page was opened. Read it again.' : e.status ? e.message : notAnswering, true)
          })
      }
    }
    box.append(
      p(m.license ? 'You have accepted the license as it is now.' : m.license_declined ? 'You declined the license.' : 'The license has changed since you accepted it. Do you accept it as it is now?'),
      el('p', { class: 'membership-actions' }, [button('I accept', answerIt(true), 'primary'), ' ', button('I decline', answerIt(false))]),
      line
    )
  }

  var pages = [
    [cfg.signin, signinPage],
    [cfg.signout, signoutPage],
    [cfg.manage, managePage],
    [cfg.subscribe, subscribePage],
    [cfg.license, licensePage],
  ]

  function start() {
    var box = document.getElementById('membership')
    if (!box) return
    var here = location.pathname
    var page = null
    for (var i = 0; i < pages.length; i++) {
      if (pages[i][0] && pages[i][0] === here) {
        page = pages[i][1]
        break
      }
    }
    if (!page) return
    box.setAttribute('aria-busy', 'true')
    get('me')
      .then(function (info) {
        box.hidden = false
        box.replaceChildren()
        page(box, info)
        box.dataset.filled = ''
      })
      .catch(function () {
        box.hidden = false
        box.append(p(notAnswering))
      })
      .then(function () {
        box.removeAttribute('aria-busy')
      })
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start)
  else start()
})()
