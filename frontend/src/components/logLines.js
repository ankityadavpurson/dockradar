// Turns raw log text into xedonium LogViewer entries.

// Docker puts "<RFC 3339 time> " before every line. Only that one space goes:
// the rest of the indentation belongs to the message (stack traces, YAML…).
const DOCKER_TIME = /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2}))(?: |$)/

// Terminal escape sequences: colours, cursor moves, window titles.
// eslint-disable-next-line no-control-regex
const ANSI = /\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])/g

const LEVELS = {
  trace: 'debug', debug: 'debug',
  info: 'info', notice: 'info',
  warn: 'warn', warning: 'warn',
  err: 'error', error: 'error', fatal: 'error', panic: 'error', critical: 'error',
}
const LEVEL_NAMES = Object.keys(LEVELS).join('|')
// level=warn, "level":"warn", severity: warn
const LEVEL_FIELD = new RegExp(`\\b(?:level|lvl|severity)["']?\\s*[=:]\\s*["']?(${LEVEL_NAMES})\\b`, 'i')
// WARN …, [warn] …, 2026-01-31 12:00:00,123 WARN …
const LEVEL_START = new RegExp(`^[\\s\\d\\-:.,/+TZ[\\]()|]*\\b(${LEVEL_NAMES})\\b`, 'i')

/** The level the line states itself, else a guess from the words in it. */
export function containerLevel(message) {
  const stated = LEVEL_FIELD.exec(message) ?? LEVEL_START.exec(message)
  if (stated) return LEVELS[stated[1].toLowerCase()]
  if (/\b(err|error|fatal|panic|exception)\b/i.test(message)) return 'error'
  if (/\b(warn|warning)\b/i.test(message)) return 'warn'
  if (/\b(debug|trace)\b/i.test(message)) return 'debug'
  return 'info'
}

/** A container log line, as Docker sends it, to a LogViewer entry. */
export function containerEntry(raw, id) {
  const timestamp = DOCKER_TIME.exec(raw)?.[1]
  const text = (timestamp ? raw.slice(timestamp.length + 1) : raw).replace(ANSI, '')
  // Progress bars redraw a line with \r: show its last state, as a terminal does.
  const message = text.split('\r').filter(Boolean).pop() ?? ''
  return { id, timestamp, message, level: containerLevel(message) }
}

/** Level of a scan/update line, from the hub's own wording. */
export function progressLevel(message) {
  // Outcomes first: a finished line may also mention what it did.
  if (/[✅✓]/u.test(message)) return 'info'
  if (message.includes('✗')) return 'error'
  if (message.includes('⚠')) return 'warn'
  // "[3/12] name: status": only the status counts, not the container's name.
  // Update lines start with "[name] ", which doesn't count either.
  const scanned = /^\s*\[\d+\/\d+\] .*: ([^:]+)$/.exec(message)
  const text = scanned ? scanned[1] : message.replace(/^\[[^\]]*\] /, '')
  if (/\b(error|failed)\b/i.test(text)) return 'error'
  if (/\bwarn(ing)?\b/i.test(text)) return 'warn'
  return 'info'
}
