import { useEffect, useState } from 'react'
import Accordion from 'xedonium/Accordion'
import Alert from 'xedonium/Alert'
import ArrowUpCircleIcon from 'xedonium/icons/ArrowUpCircle'
import Badge from 'xedonium/Badge'
import BoxIcon from 'xedonium/icons/Box'
import Button from 'xedonium/Button'
import Chip from 'xedonium/Chip'
import Drawer from 'xedonium/Drawer'
import EditIcon from 'xedonium/icons/Edit'
import FileCode2Icon from 'xedonium/icons/FileCode2'
import GlobeIcon from 'xedonium/icons/Globe'
import HardDriveIcon from 'xedonium/icons/HardDrive'
import HelperText from 'xedonium/HelperText'
import InfoIcon from 'xedonium/icons/Info'
import KeyRoundIcon from 'xedonium/icons/KeyRound'
import LinkIcon from 'xedonium/icons/Link'
import AppLoader from './AppLoader'
import LockIcon from 'xedonium/icons/Lock'
import NetworkIcon from 'xedonium/icons/Network'
import RefreshCwIcon from 'xedonium/icons/RefreshCw'
import RotateCcwIcon from 'xedonium/icons/RotateCcw'
import UnlinkIcon from 'xedonium/icons/Unlink'
import TagsIcon from 'xedonium/icons/Tags'
import TerminalIcon from 'xedonium/icons/Terminal'
import Flex from 'xedonium/Flex'
import Stack from 'xedonium/Stack'
import { api, composeApi, composeUsable, describeComposeSource, registriesApi, registryHostOf } from '../api/client'
import ConfirmDialog from './ConfirmDialog'
import { isAuthError } from './ErrorDetailDialog'
import BodyText from 'xedonium/BodyText'

const ICON = { className: 'h-4 w-4 shrink-0 text-app-soft' }

function KV({ k, v, title }) {
  if (v === null || v === undefined || v === '') return null
  return (
    <Flex gap={3} className="font-mono text-[13px]">
      <span className="w-24 shrink-0 font-sans text-app-muted">{k}</span>
      <span className="break-all text-app-soft" title={title}>{v}</span>
    </Flex>
  )
}

function Line({ children }) {
  return <BodyText as="div" className="break-all font-mono !text-[13px] !text-app-soft">{children}</BodyText>
}

function formatPorts(ports) {
  const out = []
  for (const [containerPort, bindings] of Object.entries(ports || {})) {
    if (Array.isArray(bindings) && bindings.length > 0) {
      for (const b of bindings) {
        out.push(`${b.HostIp || '0.0.0.0'}:${b.HostPort} → ${containerPort}`)
      }
    } else {
      out.push(`${containerPort} (not published)`)
    }
  }
  return out
}

const shortDigest = d => (d ? d.replace('sha256:', '').slice(0, 12) : null)

export default function ContainerDetailDrawer({
  name, hostId, hostName, onClose, container, composeCli, isBusy,
  onDirectUpdate, onComposeUpdate, onLinkCompose, onEditCompose, onComposeChanged, onAddCredentials,
  onScan, isScanning = false,
}) {
  const [data, setData] = useState(null)
  const [error, setError] = useState(null)
  const [registries, setRegistries] = useState(null)   // saved registry credentials (no passwords)

  // Registry sign-in: which registry the image comes from, and whether
  // DockRadar has credentials for it.
  const repository = container?.repository || data?.image?.split('@')[0].replace(/:[^/:]+$/, '') || ''
  const registryHost = registryHostOf(repository)
  const savedCreds = registries?.find(r => r.host === registryHost)
  const needsAuth = container?.update_status === 'error' && isAuthError(container?.error_message)

  useEffect(() => {
    registriesApi.list().then(r => setRegistries(r.registries)).catch(() => setRegistries([]))
  }, [name])

  // Action availability - driven by the list container (its resolved
  // compose_source + update_status), not the details fetch.
  const updateAvailable = container?.update_status === 'update_available'
  const hasCompose = composeUsable(container)
  const composeUnavailable = composeCli === false
  const src = container?.compose_source
  const [composeBusy, setComposeBusy] = useState(false)
  const [composeError, setComposeError] = useState(null)
  const [confirmCompose, setConfirmCompose] = useState(null)  // { title, message, label, fn } waiting on a yes

  async function composeAction(fn) {
    setComposeBusy(true)
    setComposeError(null)
    try {
      await fn({ name, host_id: hostId })
      if (onComposeChanged) await onComposeChanged()
    } catch (e) { setComposeError(e.message) }
    finally { setComposeBusy(false) }
  }

  useEffect(() => {
    setData(null); setError(null)
    api.containerDetails({ name, host_id: hostId }).then(setData).catch(e => setError(e.message))
  }, [name, hostId])

  const ports = data ? formatPorts(data.ports) : []
  const mounts = data?.volumes || []
  const envKeys = data?.environment_keys || []
  const labels = data ? Object.entries(data.labels || {}) : []
  const networks = data?.networks || []

  // Collapsed-state previews - one glance still tells the story.
  const portPreview = ports.map(p => p.split(' → ')[0]?.split(':').pop()).filter(Boolean).join(' · ')
  const mountPreview = mounts.map(m => m.split(':')[1] || m.split(':')[0]).join(' · ')
  const envPreview = envKeys.slice(0, 3).join(' · ') + (envKeys.length > 3 ? ' …' : '')
  const netPreview = [data?.network_mode, data?.restart_policy?.Name].filter(Boolean).join(' · ')
  const procPreview = [data?.entrypoint, data?.command]
    .map(v => (Array.isArray(v) ? v.join(' ') : v)).filter(Boolean).join(' ')
  const labelPreview = labels.length ? `${labels[0][0]} …` : ''

  // Sections open by default when they have something to show; the collapsed
  // header carries a one-line `preview` so nothing disappears.
  const [openKeys, setOpenKeys] = useState([])
  useEffect(() => {
    if (!data) return
    setOpenKeys([needsAuth && 'registry', ports.length > 0 && 'ports', mounts.length > 0 && 'mounts'].filter(Boolean))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [data])

  const section = (key, icon, label, { count, preview, content }) => ({
    key,
    title: (
      <Flex as="span" align="center" gap={2} className="w-full min-w-0">
        {icon}
        <span className="shrink-0 font-normal">{label}</span>
        {count > 0 && <Chip size="sm" className="shrink-0 tabular-nums">{count}</Chip>}
        {!openKeys.includes(key) && preview && (
          <span className="ml-auto min-w-0 max-w-[55%] truncate text-right font-mono text-xs font-normal text-app-muted">
            {preview}
          </span>
        )}
      </Flex>
    ),
    content: <Stack gap={2} className="pt-2">{content}</Stack>,
  })

  const accordionItems = !data ? [] : [
    section('ports', <GlobeIcon {...ICON} />, 'Ports', {
      count: ports.length, preview: portPreview || 'none',
      content: ports.length === 0 ? <Line>none published</Line> : ports.map((p, i) => <Line key={i}>{p}</Line>),
    }),
    section('mounts', <HardDriveIcon {...ICON} />, 'Mounts', {
      count: mounts.length, preview: mountPreview || 'none',
      content: mounts.length === 0 ? <Line>none captured</Line> : mounts.map((v, i) => <Line key={i}>{v}</Line>),
    }),
    section('env', <KeyRoundIcon {...ICON} />, 'Environment', {
      count: envKeys.length, preview: envPreview || 'none',
      content: (<>
        {envKeys.length === 0
          ? <Line>none</Line>
          : (
            <Flex wrap gap={2}>
              {envKeys.map(k => (
                <Chip key={k} size="sm" className="font-mono">{k}</Chip>
              ))}
            </Flex>
          )}
        <HelperText as="span">Values are hidden - they may contain secrets.</HelperText>
      </>),
    }),
    section('network', <NetworkIcon {...ICON} />, 'Network', {
      preview: netPreview || '-',
      content: (<>
        <KV k="mode" v={data.network_mode} />
        <KV k="networks" v={networks.join(', ')} />
        <KV k="hostname" v={data.hostname} />
        <KV k="restart" v={data.restart_policy?.Name} />
      </>),
    }),
    (data.command || data.entrypoint || data.user || data.working_dir) && section('process', <TerminalIcon {...ICON} />, 'Process', {
      preview: procPreview || '-',
      content: (<>
        <KV k="entrypoint" v={Array.isArray(data.entrypoint) ? data.entrypoint.join(' ') : data.entrypoint} />
        <KV k="command" v={Array.isArray(data.command) ? data.command.join(' ') : data.command} />
        <KV k="user" v={data.user} />
        <KV k="workdir" v={data.working_dir} />
      </>),
    }),
    section('compose', <FileCode2Icon {...ICON} />, 'Compose', {
      preview: describeComposeSource(src) || 'no compose file',
      content: (<>
        {src?.mode === 'stored' && (<>
          <KV k="stack" v={src.label} />
          <KV k="service" v={src.service} />
          <KV k="linked" v={src.via === 'manual' ? 'by hand' : 'automatically (same project)'} />
        </>)}
        {src?.mode === 'labels' && (<>
          <KV k="file" v="its own compose file" />
          <KV k="project" v={src.project} />
          <KV k="service" v={src.service} />
          {src.candidates?.length > 0 && (
            <HelperText>
              Also matches stack {src.candidates.map(c => c.label).join(', ')} - link it to use the stack instead.
            </HelperText>
          )}
        </>)}
        {src && !src.mode && describeComposeSource(src) && (
          <Alert tone={src.status === 'excluded' ? 'info' : 'warning'}>
            <span className="break-words">Compose: {describeComposeSource(src)}.</span>
          </Alert>
        )}
        {composeError && <Alert tone="danger"><span className="break-words">{composeError}</span></Alert>}
        <Flex wrap gap={2} className="mt-2">
          {src?.file_id && src.status !== 'excluded' && onEditCompose && (
            <Button variant="secondary" onClick={onEditCompose} tooltip="Edit the stack's compose file">
              <EditIcon className="h-3.5 w-3.5 shrink-0" />Edit compose file
            </Button>
          )}
          {onLinkCompose && (!src || src.status !== 'ok' || src.mode === 'labels') && src?.status !== 'excluded' && (
            <Button variant="secondary" onClick={onLinkCompose}
              tooltip={src?.mode === 'labels' ? 'Update it from an uploaded stack instead' : 'Link this container to a compose stack'}>
              <LinkIcon className="h-3.5 w-3.5 shrink-0" />
              {src?.status === 'conflict' || src?.status === 'service_missing' ? 'Pick the stack' : 'Link compose file'}
            </Button>
          )}
          {src?.via === 'manual' && container?.compose?.reachable && (
            <Button variant="secondary" disabled={composeBusy} onClick={() => setConfirmCompose({
                title: `Use ${name}'s own compose file?`,
                message: `The link to ${src.label} is removed, and compose updates run against the container's own compose file.`,
                label: 'Remove link', fn: composeApi.resetLink,
              })}
              tooltip="Drop the link and update from its own compose file">
              <RotateCcwIcon className="h-3.5 w-3.5 shrink-0" />Use its own file
            </Button>
          )}
          {src?.mode === 'stored' && (
            <Button variant="secondary" disabled={composeBusy} onClick={() => setConfirmCompose({
                title: `Unlink ${name}?`,
                message: (src.via === 'auto'
                  ? `It won't be linked to ${src.label} automatically any more.`
                  : `It will no longer be updated from ${src.label}.`) +
                  '\nCompose updates then use its own compose file if DockRadar can read it; otherwise it has none.',
                label: 'Unlink', fn: composeApi.disassociate,
              })}
              tooltip={src.via === 'auto' ? "Don't link it to this stack automatically" : 'Remove the link'}>
              <UnlinkIcon className="h-3.5 w-3.5 shrink-0" />Unlink
            </Button>
          )}
          {src?.status === 'excluded' && (
            <Button variant="secondary" disabled={composeBusy} onClick={() => composeAction(composeApi.resetLink)}
              tooltip="Let it be matched to its stack automatically again">
              <RotateCcwIcon className="h-3.5 w-3.5 shrink-0" />Allow automatic linking
            </Button>
          )}
        </Flex>
      </>),
    }),
    section('image', <BoxIcon {...ICON} />, 'Image', {
      preview: shortDigest(data.local_digest) || data.tag,
      content: (<>
        <KV k="image" v={data.image} />
        <KV k="tag" v={data.tag} />
        {data.latest_tag && data.latest_tag !== data.tag && <KV k="latest" v={data.latest_tag} />}
        <KV k="digest" v={data.local_digest} />
        <KV k="id" v={data.short_id} />
      </>),
    }),
    section('registry', <LockIcon {...ICON} className={`h-4 w-4 shrink-0 ${needsAuth ? 'text-red-500' : 'text-app-soft'}`} />, 'Registry', {
      preview: needsAuth ? `${registryHost} · sign-in needed`
        : savedCreds?.locked ? `${registryHost} · token unreadable`
        : savedCreds ? `${registryHost} · signed in` : registryHost,
      content: (<>
        <KV k="registry" v={registryHost} />
        <KV k="sign-in" v={registries === null ? 'checking saved credentials…'
          : savedCreds?.locked ? `saved token for ${savedCreds.username} can’t be decrypted`
          : savedCreds ? `credentials saved for ${savedCreds.username}` : 'no credentials saved'} />
        {needsAuth && (
          <Alert tone="danger" className="mt-1">
            <span className="break-words">{container.error_message}</span>
          </Alert>
        )}
        <HelperText className="leading-relaxed">
          {savedCreds?.locked
            ? 'Restore the encryption key and restart DockRadar, or enter the token again.'
            : savedCreds
            ? 'These credentials are used to check and pull this image.'
            : 'Private images need a username and access token for this registry to be checked and updated.'}
        </HelperText>
        {onAddCredentials && repository && (
          <Stack gap={0} align="start" className="mt-1">
            <Button variant={needsAuth ? 'default' : 'secondary'}
              onClick={() => onAddCredentials(registryHost, repository)}
              tooltip={`Open Settings → Registries for ${registryHost}`}>
              <LockIcon className="h-3.5 w-3.5 shrink-0" />
              {savedCreds ? `Edit credentials for ${registryHost}` : `Add credentials for ${registryHost}`}
            </Button>
          </Stack>
        )}
      </>),
    }),
    section('labels', <TagsIcon {...ICON} />, 'Labels', {
      count: labels.length, preview: labelPreview || 'none',
      content: labels.length === 0
        ? <Line>none</Line>
        : labels.map(([k, v]) => (
          <HelperText as="div" key={k} className="break-all font-mono">
            <span className="text-app-muted">{k}</span>
            {v && <span className="text-app-soft"> = {v}</span>}
          </HelperText>
        )),
    }),
    section('coverage', <InfoIcon className="h-4 w-4 shrink-0 text-amber-500" />, 'Direct update coverage', {
      preview: 'what survives an update?',
      content: (
        <HelperText className="leading-relaxed">
          Direct updates recreate this container from the configuration above.{' '}
          <span className="text-app-soft">Preserved:</span> ports, bind mounts, env vars,
          restart policy, network mode, labels, command/entrypoint.{' '}
          <span className="text-app-soft">Not preserved:</span> named volumes attached
          via <code>--mount</code>, multiple networks, and advanced options - use a
          compose association for containers that rely on them.
        </HelperText>
      ),
    }),
  ].filter(Boolean)

  const title = (
    <Flex as="span" align="center" gap={2} className="min-w-0 normal-case tracking-normal">
      <span className="truncate text-base font-semibold">{name}</span>
      {hostName && <span className="truncate text-xs font-normal text-app-muted">on {hostName}</span>}
      {data && (
        <Badge color={data.status === 'running' ? 'success' : 'warning'} badgeContent={data.status}
          className="shrink-0 capitalize" />
      )}
    </Flex>
  )

  return (
    <Drawer open onClose={onClose} title={title} width="max-w-[520px]" padded={false}>
      <Stack gap={0} className="h-full">
        {data && (
          <span className="truncate px-6 pb-3 pt-4 font-mono text-xs text-app-muted"
            title={data.local_digest || undefined}>
            {data.image}
            {data.local_digest && <span className="opacity-70"> @ {shortDigest(data.local_digest)}</span>}
          </span>
        )}

        {/* Body */}
        <Stack gap={2} className="flex-1 overflow-y-auto px-6 pb-6">
          {/* Actions - update (direct / compose) and compose file link/edit */}
          {container && (onDirectUpdate || onLinkCompose || onScan || (needsAuth && onAddCredentials)) && (
            <Stack gap={2} className="mb-1 shrink-0 sm:flex-row sm:flex-wrap sm:items-center [&>*]:w-full sm:[&>*]:w-auto">
              {onScan && (
                <Button variant="secondary" className="w-full sm:w-auto"
                  disabled={isBusy || isScanning}
                  onClick={() => onScan(container)}
                  tooltip="Check this image against its registry now">
                  <RefreshCwIcon className={`h-3.5 w-3.5 shrink-0 ${isScanning ? 'animate-spin' : ''}`} />
                  {isScanning ? 'Scanning…' : 'Scan image'}
                </Button>
              )}
              {needsAuth && onAddCredentials && repository && (
                <Button variant="secondary" className="w-full sm:w-auto"
                  onClick={() => onAddCredentials(registryHost, repository)}
                  tooltip="This image needs a registry sign-in to be checked">
                  <LockIcon className="h-3.5 w-3.5 shrink-0" />
                  Add credentials for {registryHost}
                </Button>
              )}
              {updateAvailable && hasCompose && onComposeUpdate && (
                <Button variant="secondary" className="w-full sm:w-auto"
                  disabled={isBusy || composeUnavailable}
                  onClick={() => onComposeUpdate(container)}
                  tooltip={composeUnavailable
                    ? 'Compose CLI not available in this deployment'
                    : 'Preview and update via docker compose'}>
                  <FileCode2Icon className="h-3.5 w-3.5 shrink-0" />
                  Update via compose
                </Button>
              )}
              {updateAvailable && onDirectUpdate && (
                <Button variant="warning" className="w-full sm:w-auto"
                  disabled={isBusy}
                  onClick={() => onDirectUpdate(container)}
                  tooltip="Stop, remove, and recreate with the latest image">
                  <ArrowUpCircleIcon className="h-3.5 w-3.5 shrink-0" />
                  Update (pull + recreate)
                </Button>
              )}
            </Stack>
          )}

          {error && (
            <Alert tone="danger" className="shrink-0"><span className="break-words">{error}</span></Alert>
          )}

          {!data && !error && (
            <AppLoader variant="inline" label="Loading container details…" className="justify-center py-8" />
          )}

          {data && (
            <Accordion
              multiple
              gap='sm'
              items={accordionItems}
              value={openKeys}
              onChange={setOpenKeys}
              className="shrink-0 bg-app-card [&_h3_button>span:first-child]:flex-1"
            />
          )}
        </Stack>
      </Stack>
      <ConfirmDialog open={!!confirmCompose} title={confirmCompose?.title} message={confirmCompose?.message}
        confirmLabel={confirmCompose?.label} danger
        onConfirm={() => { const { fn } = confirmCompose; setConfirmCompose(null); composeAction(fn) }}
        onCancel={() => setConfirmCompose(null)} />
    </Drawer>
  )
}
