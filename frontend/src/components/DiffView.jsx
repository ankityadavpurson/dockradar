import CodeDisplay from 'xedonium/CodeDisplay'

// CodeDisplay colors by token kind: removed lines use `tag`, added ones `string`.
const COLORS = { tag: 'var(--diff-removed)', string: 'var(--diff-added)' }

const highlightDiff = code => code.split('\n').map(line => [{
  kind: line.startsWith('- ') ? 'tag' : line.startsWith('+ ') ? 'string' : null,
  text: line,
}])

/** Render compose YAML line-by-line, highlighting lines that differ */
const DiffView = ({ current, proposed }) => {
  if (!current || !proposed) return null
  const currentLines = current.split('\n')
  const proposedLines = proposed.split('\n')
  const maxLen = Math.max(currentLines.length, proposedLines.length)

  const lines = Array.from({ length: maxLen }, (_, i) => {
    const cur = currentLines[i] ?? ''
    const prop = proposedLines[i] ?? ''
    if (cur === prop) return ['  ' + cur]
    return [cur && '- ' + cur, prop && '+ ' + prop].filter(Boolean)
  }).flat()

  return (
    <CodeDisplay code={lines.join('\n')} highlighter={highlightDiff} colors={COLORS}
      copyable={false} maxHeight={260} className="!border-0" />
  )
}

export default DiffView
