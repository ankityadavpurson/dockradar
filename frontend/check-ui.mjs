// Keeps the UI on xedonium: fails if a component renders a raw HTML element or
// imports another UI package. Runs before every build (`yarn build`).
import { readdirSync, readFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'

// Inline text formatting only: xedonium has no component for these.
const ALLOWED_TAGS = new Set(['span', 'code', 'strong'])
const ALLOWED_PACKAGES = /^(react|react-dom\/client|xedonium(\/.*)?)$/

const root = fileURLToPath(new URL('./src', import.meta.url))
const blank = text => text.replace(/[^\n]/g, ' ')   // keeps line numbers right
const problems = []

for (const entry of readdirSync(root, { recursive: true })) {
  if (!/\.[jt]sx?$/.test(entry)) continue
  const file = join(root, entry)
  const code = readFileSync(file, 'utf8')
    .replace(/\/\*[\s\S]*?\*\//g, blank)
    .replace(/(^|\s)\/\/.*$/gm, blank)
  const report = (index, message) => problems.push(
    `${relative(process.cwd(), file)}:${code.slice(0, index).split('\n').length}  ${message}`)

  for (const m of code.matchAll(/(?<![\w$)\]])<([a-z][a-z0-9-]*)(?=[\s/>])/g)) {
    if (!ALLOWED_TAGS.has(m[1])) report(m.index, `<${m[1]}> - use a xedonium component`)
  }
  for (const m of code.matchAll(/(?:from|import)\s*\(?\s*['"]([^'"]+)['"]/g)) {
    if (!m[1].startsWith('.') && !ALLOWED_PACKAGES.test(m[1])) report(m.index, `import '${m[1]}' - only xedonium is used for UI`)
  }
}

if (problems.length) {
  console.error(`UI check failed (${problems.length}):\n${problems.map(p => `  ${p}`).join('\n')}`)
  process.exit(1)
}
console.log('UI check passed: only xedonium components are used.')
