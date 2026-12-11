import { useMemo } from 'react'
import Badge from 'xedonium/Badge'
import BoxIcon from 'xedonium/icons/Box'
import DataGrid from 'xedonium/DataGrid'
import Loader from 'xedonium/Loader'
import ShieldCheckIcon from 'xedonium/icons/ShieldCheck'
import TagIcon from 'xedonium/icons/Tag'
import TextLink from 'xedonium/TextLink'
import Chip from 'xedonium/Chip'
import Flex from 'xedonium/Flex'
import Stack from 'xedonium/Stack'
import CheckBox from './CheckBox'
import RowMenu, { AUTO_UPDATE_LABELS } from './RowMenu'
import RefreshCwIcon from 'xedonium/icons/RefreshCw'
import BodyText from 'xedonium/BodyText'
import HelperText from 'xedonium/HelperText'
import StatusDot from './StatusDot'
import ServerIcon from 'xedonium/icons/Server'
import { containerKey } from '../api/client'

const STATUS_CFG = {
  up_to_date:       { label: 'Up to date',       color: 'success'   },
  update_available: { label: 'Update available', color: 'warning'   },
  error:            { label: 'Error',            color: 'danger'    },
  unknown:          { label: 'Unknown',          color: 'secondary' },
}

export const DOCKER_DOT = {
  running: 'success',
  exited:  'danger',
  paused:  'warning',
}
export const DEFAULT_DOT = 'secondary'

/** Look of a row whose container isn't running. */
export const DIMMED_STYLE = { filter: 'saturate(0.4) opacity(0.7)' }

function shortDigest(digest) {
  if (!digest) return null
  const hash = digest.startsWith('sha256:') ? digest.slice(7) : digest
  return hash.slice(0, 8)
}

/** Inline pill built on xedonium's standalone Badge. */
function Pill({ color, children, className = '', ...rest }) {
  return (
    <Badge color={color} className={className} {...rest}
      badgeContent={<Flex as="span" inline align="center" gap={1} className="px-1">{children}</Flex>} />
  )
}

/**
 * Tag rendering: `latest` is the common case and carries no signal, so it is
 * plain muted text. Pinned versions get the boxed emphasis; outdated tags are
 * struck through; digest-pins are truncated with the full digest in a tooltip.
 */
function TagLabel({ container: c }) {
  const isDigestTag = c.tag.startsWith('sha256:')
  const label = isDigestTag ? `${c.tag.slice(0, 15)}…` : c.tag

  if (c.update_status === 'update_available') {
    return <span className="inline-block font-mono text-[13px] text-app-muted line-through">{label}</span>
  }
  if (c.tag === 'latest') {
    return <span className="inline-block font-mono text-[13px] text-app-muted">latest</span>
  }
  return (
    <Chip size="sm" className="w-fit font-mono !text-[13px]" title={isDigestTag ? c.tag : undefined}>
      {label}
    </Chip>
  )
}

export function VersionCheckCell({ container }) {
  const { tag, latest_tag, update_status, local_digest, digest_verified } = container
  const tagsMatch = !latest_tag || latest_tag === tag || latest_tag === 'unknown'

  if (update_status === 'unknown' || update_status === 'error') {
    return <span className="text-app-muted">-</span>
  }

  // A newer tag exists - the genuinely interesting tag-level state.
  if (!tagsMatch) {
    return <Pill color="warning" title={`Newer tag available: ${latest_tag}`}>
      <TagIcon className="h-3 w-3 shrink-0" />→ {latest_tag}
    </Pill>
  }

  // Same tag, but the image was rebuilt upstream.
  if (update_status === 'update_available') {
    return <Pill color="warning"
      title={`Same tag, but the image was rebuilt upstream\nLocal digest: ${local_digest ?? 'unknown'}`}>
      <ShieldCheckIcon className="h-3 w-3 shrink-0" />Digest changed
    </Pill>
  }

  // Fully verified: tag and digest both match upstream.
  if (digest_verified) {
    return <Pill color="success" title={`Tag and digest match upstream\n${local_digest}`}>
      <ShieldCheckIcon className="h-3 w-3 shrink-0" />Verified
    </Pill>
  }

  // Tag matches, but the image content wasn't verified: no local digest, or
  // the registry's digest couldn't be fetched.
  return <Pill color="secondary"
    title="Tag matches upstream, but the image digest couldn't be compared">
    <TagIcon className="h-3 w-3 shrink-0" />Tag match
  </Pill>
}

// Priority for the default sort: actionable states first.
const STATUS_ORDER = { update_available: 0, error: 1, unknown: 2, up_to_date: 3 }

/** The container's Docker host; flagged when its agent is offline. */
export function HostLabel({ container: c, className = '' }) {
  return (
    <Flex as="span" inline align="center" gap={1} className={`min-w-0 text-xs text-app-muted ${className}`}
      title={c.host_online === false ? `${c.host_name}: agent offline - showing the last known state` : `Host: ${c.host_name}`}>
      {/* Icon and name stay together; only the "offline" pill may wrap below. */}
      <span className="inline-flex min-w-0 items-center gap-1">
        <ServerIcon className="h-3 w-3 shrink-0" />
        <span className="truncate">{c.host_name}</span>
      </span>
      {c.host_online === false && <Pill color="secondary" className="shrink-0">offline</Pill>}
    </Flex>
  )
}

/** Compact card used below the md breakpoint instead of the table row. */
function ContainerCard({
  c, isSel, refreshing, isUpdating, hasCompose, assoc, composeUnavailable, isBusy, showHost,
  onToggleSelect, onConfirmUpdate, onComposeUpdate, onConfirmDelete, onShowDetails, onShowError,
  onScan, scanningKeys = new Set(), onToggleAutoUpdate,
}) {
  const dot = DOCKER_DOT[c.status] ?? DEFAULT_DOT
  const isRunning = c.status === 'running'

  return (
    <Stack gap={1} className={`border-b border-app-border px-4 py-2.5 ${isSel ? 'bg-app-bg' : ''} ${isRunning ? '' : 'opacity-70 saturate-[0.4]'}`}>
      <Flex align="center" gap={2} className="min-w-0">
        <CheckBox id={`card-check-${c.id}`} ariaLabel={`Select ${c.name}`}
          checked={isSel} onChange={() => onToggleSelect(c.id)} />
        <StatusDot color={dot}
          role="img" aria-label={`Container ${c.status}`} />
        <TextLink linkComponent="button" type="button" className="truncate text-left text-sm font-semibold"
          title={`View details for ${c.name}`}
          onClick={() => onShowDetails && onShowDetails(c)}>
          {c.name}
        </TextLink>
        <StoppedBadge status={c.status} />
        <AutoUpdateBadge mode={c.auto_update} />
        <Flex align="center" gap={2} className="ml-auto shrink-0">
          <RowMenu container={c} hasCompose={hasCompose} isBusy={isBusy}
            composeService={assoc?.service_name || c.compose?.service} composeUnavailable={composeUnavailable}
            onConfirmUpdate={onConfirmUpdate} onComposeUpdate={onComposeUpdate}
            onConfirmDelete={onConfirmDelete} onShowDetails={onShowDetails}
            onScan={onScan} isScanning={scanningKeys.has(containerKey(c))}
            onToggleAutoUpdate={onToggleAutoUpdate} />
        </Flex>
      </Flex>

      <HelperText as="div" className="truncate font-mono">{c.repository}</HelperText>
      {(showHost || c.host_online === false) && <HostLabel container={c} />}

      <Flex align="center" wrap gap={2}>
        <TagLabel container={c} />
        {isUpdating
          ? <UpdatingPill />
          : refreshing
            ? <CheckingPill label="Checking registry…" />
            : (<>
                <VersionCheckCell container={c} />
                <StatusPill status={c.update_status} errorMessage={c.error_message}
                  onShowError={() => onShowError && onShowError(c)} />
              </>)}
      </Flex>
    </Stack>
  )
}

/** Marks a container DockRadar updates by itself after a scan. */
export function AutoUpdateBadge({ mode }) {
  if (!mode || mode === 'off') return null
  return (
    <Pill color="info" className="shrink-0"
      title={`Auto-update on (${AUTO_UPDATE_LABELS[mode] ?? mode}) - applied after each scan that finds a new image`}>
      <RefreshCwIcon className="h-3 w-3 shrink-0" />Auto
    </Pill>
  )
}

export function StoppedBadge({ status }) {
  if (status === 'running') return null
  const color = status === 'exited' ? 'danger' : status === 'paused' ? 'warning' : 'secondary'
  return <Pill color={color} className="shrink-0 capitalize">{status}</Pill>
}

export function StatusPill({ status, errorMessage, onShowError }) {
  const s = STATUS_CFG[status] ?? STATUS_CFG.unknown
  // On error, the pill becomes a button that opens a dialog with the scan
  // reason (adds click + keyboard activation).
  const clickable = status === 'error' && !!errorMessage && !!onShowError
  return (
    <Pill
      color={s.color}
      className={clickable ? 'cursor-pointer hover:opacity-80' : ''}
      role={clickable ? 'button' : undefined}
      tabIndex={clickable ? 0 : undefined}
      aria-label={clickable ? 'View error details' : undefined}
      onClick={clickable ? onShowError : undefined}
      onKeyDown={clickable
        ? (e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onShowError() } })
        : undefined}>
      <StatusDot className="[&>span]:!h-1.5 [&>span]:!w-1.5 [&>span]:!bg-current" />
      {s.label}
    </Pill>
  )
}

/** Shown in a row while its image is being checked against the registry. */
export function CheckingPill({ label = 'Scanning…' }) {
  return (
    <Pill color="secondary">
      <Loader variant="spinner" size='sm' label="Checking this image against its registry" />
      {label}
    </Pill>
  )
}

/** Shown in a row whose image is currently being pulled + recreated. */
export function UpdatingPill() {
  return (
    <Pill color="warning">
      <Loader variant="spinner" size='sm' label="Pulling the new image and recreating the container" />
      Updating…
    </Pill>
  )
}

export default function ContainerTable({
  containers, isFiltered = false, selected, isBusy,
  scanning = false, updating = false, updatingKeys = new Set(), scanningKeys = new Set(),
  composeCli = true, showHost = false,
  onToggleSelect, onConfirmUpdate, onConfirmDelete,
  associations = {}, onComposeUpdate, onShowDetails, onShowError, onScan, onToggleAutoUpdate,
}) {
  // compose_cli is false when the deployment has no `docker compose` CLI
  // (e.g. an older container image). Treat undefined as available.
  const composeUnavailable = composeCli === false

  // Default order: actionable states first, then by name. Clicking a sortable
  // column header in the grid overrides this.
  const sorted = useMemo(() => [...containers].sort((a, b) =>
    ((STATUS_ORDER[a.update_status] ?? 9) - (STATUS_ORDER[b.update_status] ?? 9))
    || a.name.localeCompare(b.name)), [containers])

  if (containers.length === 0) {
    return (
      <Stack align="center" justify="center" gap={0} className="py-20 text-app-muted">
        <BoxIcon className="h-10 w-10 shrink-0 mb-4" />
        {isFiltered ? (
          <>
            <BodyText className="mb-1 !text-base font-semibold">No matching containers</BodyText>
            <BodyText className="!text-app-muted">Nothing matches the current search or filter - clear them to see all containers.</BodyText>
          </>
        ) : (
          <>
            <BodyText className="mb-1 !text-base font-semibold">No containers found</BodyText>
            <BodyText className="!text-app-muted">Select <span className="font-semibold text-app-text">Scan</span> to discover Docker containers.</BodyText>
          </>
        )}
      </Stack>
    )
  }

  // Stopped containers are dimmed (the grid has no per-row class, so each cell does it).
  const dim = (c, node) => (
    <Stack gap={0} align="start" style={c.status === 'running' ? undefined : DIMMED_STYLE}>{node}</Stack>
  )

  // Column widths (the checkbox and ⋮ columns stay narrow): the name gets the
  // most room, the rest share what's left evenly. Without the Host column the
  // name takes its share.
  const W = showHost
    ? { name: '28%', host: '13%', tag: '15%', version: '18%', status: '18%' }
    : { name: '34%', tag: '17%', version: '20%', status: '20%' }

  const columns = ([
    {
      key: 'name', header: 'Container', sortable: true, width: W.name,
      render: c => dim(c, (
        <>
          <Flex align="center" gap={2}>
            <StatusDot color={DOCKER_DOT[c.status] ?? DEFAULT_DOT}
              title={c.status} role="img" aria-label={`Container ${c.status}`} />
            <TextLink linkComponent="button" type="button" className="text-left text-sm font-semibold"
              title={`View details for ${c.name}`}
              onClick={() => onShowDetails && onShowDetails(c)}>
              {c.name}
            </TextLink>
            <StoppedBadge status={c.status} />
            <AutoUpdateBadge mode={c.auto_update} />
          </Flex>
          <span className="font-mono text-xs text-app-muted">{c.repository}</span>
          <HelperText as="div" className="font-mono !text-[11px] opacity-70">{c.short_id}</HelperText>
          {!showHost && c.host_online === false && <HostLabel container={c} />}
        </>
      )),
    },
    ...(showHost ? [{
      key: 'host_name', header: 'Host', sortable: true, width: W.host,
      // flex-wrap: the "offline" pill drops under the name instead of widening the column.
      render: c => dim(c, <HostLabel container={c} className="flex-wrap" />),
    }] : []),
    {
      key: 'tag', header: 'Tag / Digest', width: W.tag,
      render: c => dim(c, (
        <Stack gap={1}>
          <TagLabel container={c} />
          {c.local_digest && (
            <span className="font-mono text-xs text-app-muted opacity-70" title={c.local_digest}>
              {shortDigest(c.local_digest)}
            </span>
          )}
        </Stack>
      )),
    },
    {
      key: '_version', header: 'Version', width: W.version,
      render: c => dim(c, updatingKeys.has(containerKey(c))
        ? <span className="text-[13px] text-app-muted">-</span>
        : scanning || scanningKeys.has(containerKey(c))
          ? <span className="text-[13px] text-app-muted">Checking registry…</span>
          : <VersionCheckCell container={c} />),
    },
    {
      key: 'update_status', header: 'Status', sortable: true, width: W.status,
      accessor: c => STATUS_ORDER[c.update_status] ?? 9,
      render: c => dim(c, updatingKeys.has(containerKey(c))
        ? <UpdatingPill />
        : scanning || scanningKeys.has(containerKey(c))
          ? <CheckingPill />
          : <StatusPill status={c.update_status} errorMessage={c.error_message}
              onShowError={() => onShowError && onShowError(c)} />),
    },
    {
      key: '_actions', header: 'Actions', align: 'right', width: 72,
      render: c => {
        const assoc = associations[containerKey(c)]
        const hasCompose = !!assoc || !!c.compose
        return (
          <Flex align="center" justify="end" gap={2}>
            <RowMenu container={c} hasCompose={hasCompose} isBusy={isBusy}
              composeService={assoc?.service_name || c.compose?.service} composeUnavailable={composeUnavailable}
              onConfirmUpdate={onConfirmUpdate} onComposeUpdate={onComposeUpdate}
              onConfirmDelete={onConfirmDelete} onShowDetails={onShowDetails}
              onScan={onScan} isScanning={scanningKeys.has(containerKey(c))}
            onToggleAutoUpdate={onToggleAutoUpdate} />
          </Flex>
        )
      },
    },
  ]).map(col => ({ ...col, headerClassName: 'whitespace-nowrap' }))  // headings stay on one line

  // The grid reports the full next selection; the app toggles per id, so apply the difference.
  function handleSelectionChange(next) {
    const nextSet = new Set(next)
    for (const id of nextSet) if (!selected.has(id)) onToggleSelect(id)
    for (const id of selected) if (!nextSet.has(id)) onToggleSelect(id)
  }

  return (
    <>
    {/* Mobile: card list */}
    <Stack gap={0} className="lg:hidden">
      {sorted.map(c => (
        <ContainerCard key={c.id}
          c={c}
          isSel={selected.has(c.id)}
          refreshing={scanning || scanningKeys.has(containerKey(c))}
          isUpdating={updatingKeys.has(containerKey(c))}
          hasCompose={!!associations[containerKey(c)] || !!c.compose}
          assoc={associations[containerKey(c)]}
          composeUnavailable={composeUnavailable}
          isBusy={isBusy}
          showHost={showHost}
          onToggleSelect={onToggleSelect}
          onConfirmUpdate={onConfirmUpdate}
          onComposeUpdate={onComposeUpdate}
          onConfirmDelete={onConfirmDelete}
          onShowDetails={onShowDetails}
          onScan={onScan}
          onToggleAutoUpdate={onToggleAutoUpdate}
          scanningKeys={scanningKeys}
          onShowError={onShowError}
        />
      ))}
    </Stack>

    {/* Desktop: data grid */}
    <Stack gap={0} className="hidden min-w-0 lg:flex">
      <DataGrid
        caption="Containers"
        columns={columns}
        rows={sorted}
        rowKey="id"
        selectable
        selected={[...selected]}
        onSelectionChange={handleSelectionChange}
        pageSize={50}
        empty="No containers"
        className="!gap-0 [&>div:first-child]:border-0 [&>div:last-child]:items-end [&>div:last-child]:border-t [&>div:last-child]:border-app-border [&>div:last-child]:px-4 [&>div:last-child]:py-3"
      />
    </Stack>
    </>
  )
}
