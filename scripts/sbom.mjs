// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

// sbom.mjs: write the bill of materials.
//
//   node scripts/sbom.mjs          (make sbom)
//
// The binary carries other projects' code: the vendored Go modules, one
// of which (go-sqlite3) carries SQLite, which is in the public domain.
// This lists them in sbom.spdx.json (SPDX 2.3)
// and puts their license texts and copyright lines in
// THIRD-PARTY-NOTICES, which the MIT, BSD and Apache licenses require to
// go with a binary.  Those files keep their own licenses: nothing here
// relicenses them.
//
// A license that is not on ALLOWED stops it: adding one is the
// maintainers' call.
// internal/sbom checks, in go test, that the files are current.

import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const rd = (...p) => fs.readFileSync(path.join(root, ...p), 'utf8')

export const ALLOWED = ['MIT', 'BSD-2-Clause', 'BSD-3-Clause', 'ISC', 'Apache-2.0', 'MIT AND Apache-2.0', '(MPL-2.0 OR Apache-2.0)']

const version = rd('internal', 'version', 'version.go').match(/^var Version = "(.*)"$/m)[1]

// The license files of a package directory, by name.
function licenseFiles(dir) {
  return fs.readdirSync(dir).filter((f) => /^(licen[cs]e|copying|notice)/i.test(f)).sort()
}

// What a Go module's LICENSE says it is.  An unknown text stops the
// run: work it out by hand and teach this function.
function goLicense(text, mod) {
  const mit = /Permission is hereby granted, free of charge/.test(text)
  const apache = /Apache License[\s\S]*Version 2\.0/.test(text)
  if (mit && apache) return 'MIT AND Apache-2.0'
  if (mit) return 'MIT'
  if (apache) return 'Apache-2.0'
  throw new Error(`sbom: the license of ${mod} is not recognised; read vendor/${mod}/LICENSE`)
}

function copyrights(texts) {
  const lines = new Set()
  for (const t of texts) {
    for (const l of t.split('\n')) if (/^\s*Copyright\s/.test(l) && !/\[yyyy\]/.test(l)) lines.add(l.trim())
  }
  return lines.size ? [...lines].join('\n') : 'NOASSERTION'
}

const components = []

// The vendored Go modules.
for (const line of rd('vendor', 'modules.txt').split('\n')) {
  const m = line.match(/^# (\S+) (\S+)$/)
  if (!m) continue
  const [, mod, ver] = m
  const dir = path.join(root, 'vendor', mod)
  const files = licenseFiles(dir)
  if (!files.length) throw new Error(`sbom: vendor/${mod} has no license file`)
  const texts = files.map((f) => fs.readFileSync(path.join(dir, f), 'utf8'))
  components.push({
    name: mod, version: ver, kind: 'golang',
    license: goLicense(texts.join('\n'), mod),
    download: 'https://' + mod,
    purl: `pkg:golang/${mod}@${ver}`,
    copyright: copyrights(texts),
    files: files.map((f, i) => ({ name: `vendor/${mod}/${f}`, text: texts[i] })),
  })
}

const bad = components.filter((c) => !ALLOWED.includes(c.license))
if (bad.length) {
  for (const c of bad) console.error(`sbom: ${c.name} ${c.version} is licensed "${c.license}", which is not on the allowed list`)
  process.exit(1)
}

const id = (c) => 'SPDXRef-' + c.kind + '-' + (c.name + '-' + c.version).replace(/[^A-Za-z0-9.-]+/g, '-')
const packages = [
  {
    name: 'populi', SPDXID: 'SPDXRef-populi', versionInfo: version,
    supplier: 'Organization: Obtuse Networking LLC',
    downloadLocation: 'NOASSERTION', filesAnalyzed: false,
    licenseConcluded: 'MIT', licenseDeclared: 'MIT',
    copyrightText: 'Copyright (c) 2026 Obtuse Networking LLC',
  },
  ...components.map((c) => ({
    name: c.name, SPDXID: id(c), versionInfo: c.version,
    downloadLocation: c.download, filesAnalyzed: false,
    licenseConcluded: 'NOASSERTION', licenseDeclared: c.license,
    copyrightText: c.copyright,
    externalRefs: [{ referenceCategory: 'PACKAGE-MANAGER', referenceType: 'purl', referenceLocator: c.purl }],
  })),
]
const relationships = [
  { spdxElementId: 'SPDXRef-DOCUMENT', relationshipType: 'DESCRIBES', relatedSpdxElement: 'SPDXRef-populi' },
  ...components.map((c) => ({ spdxElementId: 'SPDXRef-populi', relationshipType: 'CONTAINS', relatedSpdxElement: id(c) })),
]

// The creation time changes only when the contents do, so that running
// this twice gives the same file.
const out = path.join(root, 'sbom.spdx.json')
let created = new Date().toISOString().replace(/\.\d+Z$/, 'Z')
try {
  const old = JSON.parse(fs.readFileSync(out, 'utf8'))
  if (JSON.stringify(old.packages) === JSON.stringify(packages)) created = old.creationInfo.created
} catch { /* none yet */ }
const doc = {
  spdxVersion: 'SPDX-2.3',
  dataLicense: 'CC0-1.0',
  SPDXID: 'SPDXRef-DOCUMENT',
  name: `populi-${version}`,
  documentNamespace: `https://github.com/obtusenet/populi/spdx/populi-${version}`,
  creationInfo: { created, creators: ['Organization: Obtuse Networking LLC', 'Tool: scripts/sbom.mjs'] },
  packages,
  relationships,
}
fs.writeFileSync(out, JSON.stringify(doc, null, 2) + '\n')

let notices = `Third-party notices for populi ${version}

populi is Copyright (c) 2026 Obtuse Networking LLC and is licensed under
the MIT license (LICENSE).  The populi program also contains the
components below, which are other projects' work under their own
licenses.  Their license texts follow, as those licenses require.
sbom.spdx.json lists the same components in SPDX 2.3.

github.com/mattn/go-sqlite3 includes SQLite, whose authors put it in
the public domain (https://sqlite.org/copyright.html); it asks for no
notice.

`
for (const c of components) notices += `  ${c.name} ${c.version} (${c.license})\n`
for (const c of components) {
  notices += `\n${'='.repeat(72)}\n${c.name} ${c.version}\nLicense: ${c.license}\nSource: ${c.download}\n`
  for (const f of c.files) notices += `\n--- ${f.name}\n\n${f.text.replace(/\s+$/, '')}\n`
}
fs.writeFileSync(path.join(root, 'THIRD-PARTY-NOTICES'), notices)
console.log(`sbom: ${components.length} components; wrote sbom.spdx.json and THIRD-PARTY-NOTICES`)
