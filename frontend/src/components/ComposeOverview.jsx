import { useMemo, useState } from 'react'
import Button from 'xedonium/Button'
import Card from 'xedonium/Card'
import Chip from 'xedonium/Chip'
import Flex from 'xedonium/Flex'
import Stack from 'xedonium/Stack'
import Table from 'xedonium/Table'
import ArrowRightIcon from 'xedonium/icons/ArrowRight'
import LinkIcon from 'xedonium/icons/Link'
import { containerKey, describeComposeSource } from '../api/client'
import StatusDot from './StatusDot'

const ICON = 'h-3.5 w-3.5 shrink-0'
const SMALL_BTN = 'h-7 !px-2 !py-0 !gap-1 !tracking-wider'

/** Which filter a container falls under, from its compose_source. */
function categoryOf(c) {
  const s = c.compose_source
  if (!s) return c.compose ? 'own' : 'none'
  if (s.status === 'ok') return s.mode === 'labels' ? 'own' : 'stack'
  if (s.status === 'none') return 'none'
  return 'issue'   // conflict, service_missing, excluded
}

const FILTERS = [
  { id: 'all', label: 'All' },
  { id: 'stack', label: 'Linked to a stack' },
  { id: 'own', label: 'Own compose file' },
  { id: 'none', label: 'No compose file' },
  { id: 'issue', label: 'Needs attention' },
]

/** How the container got its compose file, as a pill. */
function SourceChip({ s, category }) {
  if (category === 'stack') {
    return s.via === 'manual'
      ? <Chip size="sm" tone="info">linked</Chip>
      : <Chip size="sm" tone="success">auto</Chip>
  }
  if (category === 'own') return <Chip size="sm">own file</Chip>
  if (category === 'none') return <Chip size="sm" tone="warning">none</Chip>
  if (s?.status === 'conflict') return <Chip size="sm" tone="warning">conflict</Chip>
  if (s?.status === 'service_missing') return <Chip size="sm" tone="danger">broken link</Chip>
  return <Chip size="sm">not linked</Chip>
}

/**
 * Every container and the compose file its updates use: a stack (linked by
 * hand or matched automatically), its own compose file, or none - with a way
 * to open the stack or link one.
 */
export default function ComposeOverview({ containers, onOpenStack, onLink }) {
  const [filter, setFilter] = useState('all')
  const multiHost = new Set(containers.map(c => c.host_id)).size > 1

  const rows = useMemo(() => containers
    .map(c => ({ ...c, _key: containerKey(c), _cat: categoryOf(c) }))
    .sort((a, b) => a.name.localeCompare(b.name)), [containers])
  const counts = useMemo(() => rows.reduce((acc, r) => {
    acc[r._cat] = (acc[r._cat] || 0) + 1
    return acc
  }, { all: rows.length }), [rows])

  const columns = [
    {
      key: 'name', header: 'Container',
      render: c => (
        <Flex align="center" gap={2} className="min-w-0">
          <StatusDot color={c.status === 'running' ? 'success' : 'secondary'} />
          <Stack gap={0} className="min-w-0">
            <span className="truncate text-sm font-semibold text-app-text" title={c.name}>{c.name}</span>
            {multiHost && <span className="truncate text-xs text-app-muted">{c.host_name}</span>}
          </Stack>
        </Flex>
      ),
    },
    {
      key: 'image', header: 'Image',
      render: c => <span className="block max-w-[16rem] truncate font-mono text-xs text-app-soft" title={c.image_name}>{c.image_name}</span>,
    },
    {
      key: 'compose', header: 'Compose file',
      render: c => {
        const s = c.compose_source
        if (c._cat === 'stack') {
          return (
            <Button variant="flat" onClick={() => onOpenStack(s.file_id)} tooltip="Open the stack"
              className="!h-auto !justify-start !p-0 !normal-case !tracking-normal">
              <span className="truncate font-mono text-[13px] text-app-text">{s.label}</span>
              <span className="truncate font-mono text-xs text-app-muted">/ {s.service}</span>
            </Button>
          )
        }
        if (c._cat === 'own') {
          return <span className="text-[13px] text-app-soft">its own file · project <code>{s?.project || c.compose?.project}</code></span>
        }
        if (c._cat === 'none') return <span className="text-[13px] text-app-muted">-</span>
        return <span className="text-[13px] text-app-soft">{describeComposeSource(s)}</span>
      },
    },
    { key: 'via', header: 'Status', render: c => <SourceChip s={c.compose_source} category={c._cat} /> },
    {
      key: 'action', header: '', align: 'right',
      render: c => c._cat === 'stack' ? (
        <Button variant="flat" onClick={() => onOpenStack(c.compose_source.file_id)} className={SMALL_BTN}>
          Open stack<ArrowRightIcon className={ICON} />
        </Button>
      ) : (
        <Button variant="secondary" onClick={() => onLink(c)} className={SMALL_BTN}
          tooltip={c._cat === 'own' ? 'Update it from an uploaded stack instead' : 'Link it to a compose file'}>
          <LinkIcon className={ICON} />{c._cat === 'own' ? 'Use a stack' : 'Link'}
        </Button>
      ),
    },
  ]

  return (
    <Card title="All containers" headingLevel={2} padded={false}
      subtitle="Which compose file each container's compose updates use.">
      <Flex wrap gap={2} className="border-b border-app-border px-4 py-3">
        {FILTERS.map(f => (
          <Chip key={f.id} selected={filter === f.id} onClick={() => setFilter(f.id)}
            disabled={f.id !== 'all' && !counts[f.id]}>
            {f.label} <span className="tabular-nums">{counts[f.id] || 0}</span>
          </Chip>
        ))}
      </Flex>
      <Table
        caption="Containers and their compose files"
        columns={columns}
        rows={rows}
        rowKey="_key"
        isRowHidden={r => filter !== 'all' && r._cat !== filter}
        empty={containers.length === 0 ? 'No containers found. Run a scan first.' : 'No container matches this filter.'}
        className="[&_td]:align-middle border-0"
      />
    </Card>
  )
}
