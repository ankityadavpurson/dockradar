import { useCallback, useEffect, useRef, useState } from 'react'
import ActionMenu from 'xedonium/ActionMenu'
import Alert from 'xedonium/Alert'
import Badge from 'xedonium/Badge'
import AppLoader from './AppLoader'
import BodyText from 'xedonium/BodyText'
import Button from 'xedonium/Button'
import Card from 'xedonium/Card'
import CodeDisplay from 'xedonium/CodeDisplay'
import Flex from 'xedonium/Flex'
import HelperText from 'xedonium/HelperText'
import Input from 'xedonium/Input'
import Label from 'xedonium/Label'
import Stack from 'xedonium/Stack'
import Tabs from 'xedonium/Tabs'
import LockIcon from 'xedonium/icons/Lock'
import MoreVerticalIcon from 'xedonium/icons/MoreVertical'
import PencilIcon from 'xedonium/icons/Pencil'
import PlusIcon from 'xedonium/icons/Plus'
import RotateCwIcon from 'xedonium/icons/RotateCw'
import SaveIcon from 'xedonium/icons/Save'
import ServerIcon from 'xedonium/icons/Server'
import Trash2Icon from 'xedonium/icons/Trash2'
import UnlockIcon from 'xedonium/icons/Unlock'
import { hostsApi } from '../api/client'
import ConfirmDialog from './ConfirmDialog'
import Modal from './Modal'
import StatusDot from './StatusDot'
import { BTN, BTN_SM, INPUT } from './compact'

/** "3 min ago" for a timestamp, or "never". */
function ago(iso) {
  if (!iso) return 'never'
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000)
  if (s < 60) return 'just now'
  if (s < 3600) return `${Math.floor(s / 60)} min ago`
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`
  return new Date(iso).toLocaleString()
}

function hostDetails(h) {
  const parts = []
  if (h.agent_version) parts.push(`agent ${h.agent_version}`)
  if (h.docker_version) parts.push(`Docker ${h.docker_version}`)
  if (h.os_arch) parts.push(h.os_arch)
  if (h.online && !h.docker_connected) parts.push("can't reach Docker")
  return parts.join(' · ')
}

/**
 * Settings → Hosts: the Docker hosts this hub manages. Adding a host (or
 * rotating its token) shows the token once, with install commands for the
 * agent. Changes are saved immediately.
 */
export default function HostsCard({ notify, onChanged }) {
  const [hosts, setHosts] = useState(null)
  const [loadError, setLoadError] = useState(null)
  const [adding, setAdding] = useState(null)        // name being typed | null
  const [renaming, setRenaming] = useState(null)    // { id, name } | null
  const [errors, setErrors] = useState({})
  const [busy, setBusy] = useState(null)
  const [enrolment, setEnrolment] = useState(null)  // answer of create / rotate-token
  const [confirm, setConfirm] = useState(null)      // { kind: 'remove' | 'rotate', host }

  // Loads in flight: the 15 s timer skips a tick while one is still waiting.
  const inFlightRef = useRef(0)

  const load = useCallback(async () => {
    setLoadError(null)
    inFlightRef.current++
    try {
      setHosts((await hostsApi.list()).hosts)
    } catch (e) {
      setLoadError(e.message)
    } finally {
      inFlightRef.current--
    }
  }, [])

  useEffect(() => {
    load()
    // online state and last seen
    const t = setInterval(() => {
      if (inFlightRef.current === 0) load()
    }, 15_000)
    return () => clearInterval(t)
  }, [load])

  // The host row's ⋮ menu: read-only toggle, rename, and (remote hosts only) token and removal.
  const hostMenuItems = h => [
    {
      key: 'readonly',
      label: h.readonly ? 'Allow updates' : 'Make read-only',
      description: h.readonly ? 'DockRadar may update its containers again' : 'Scan only - DockRadar won\'t update its containers',
      icon: h.readonly ? <UnlockIcon /> : <LockIcon />,
      disabled: busy === `ro:${h.id}`,
      onClick: () => setReadOnly(h, !h.readonly),
    },
    {
      key: 'rename',
      label: 'Rename',
      icon: <PencilIcon />,
      onClick: () => { setRenaming({ id: h.id, name: h.name }); setErrors({}) },
    },
    !h.is_local && {
      key: 'rotate',
      label: 'New token',
      description: 'The agent must be restarted with it',
      icon: <RotateCwIcon />,
      hasDialog: true,
      disabled: busy === `rotate:${h.id}`,
      onClick: () => setConfirm({ kind: 'rotate', host: h }),
    },
    !h.is_local && {
      key: 'remove',
      label: 'Remove host',
      icon: <Trash2Icon />,
      tone: 'danger',
      hasDialog: true,
      disabled: busy === `remove:${h.id}`,
      onClick: () => setConfirm({ kind: 'remove', host: h }),
    },
  ].filter(Boolean)

  function handleError(e) {
    if (e.status === 422 && e.detail?.errors) setErrors(e.detail.errors)
    else notify?.(e.message, 'error')
  }

  async function run(key, fn) {
    setBusy(key)
    setErrors({})
    try {
      await fn()
      await load()
      onChanged?.()
    } catch (e) {
      handleError(e)
    } finally {
      setBusy(null)
    }
  }

  const create = () => run('create', async () => {
    const res = await hostsApi.create(adding.trim())
    setAdding(null)
    setEnrolment({ ...res, created: true })
  })

  const rename = () => run(`rename:${renaming.id}`, async () => {
    await hostsApi.update(renaming.id, { name: renaming.name.trim() })
    notify?.('Host renamed.', 'success')
    setRenaming(null)
  })

  const setReadOnly = (h, readonly) => run(`ro:${h.id}`, async () => {
    await hostsApi.update(h.id, { readonly })
    notify?.(readonly ? `${h.name} is now read-only: it's only monitored.` : `${h.name} can be updated again.`, 'success')
  })

  const rotate = (h) => run(`rotate:${h.id}`, async () => {
    setEnrolment({ ...(await hostsApi.rotateToken(h.id)), created: false })
  })

  const remove = (h) => run(`remove:${h.id}`, async () => {
    await hostsApi.remove(h.id)
    notify?.(`${h.name} removed.`, 'success')
  })

  return (
    <Stack gap={0} id="hosts-card" className="scroll-mt-4">
      <Card
        title={<span className='font-bold text-lg'>Hosts</span>}
        headingLevel={2}
        padded={false}
        className="overflow-hidden"
        subtitle="The Docker hosts DockRadar watches. Each remote host runs a small agent that connects out to this hub - no ports to open on the host. Saved immediately."
      >
        <Stack gap={0} className="divide-y divide-app-border">
          {loadError && (
            <Stack gap={0} className="px-4 py-3">
              <Alert tone="danger"><span className="break-words">Couldn’t load hosts: {loadError}</span></Alert>
            </Stack>
          )}

          {hosts === null && !loadError && (
            <AppLoader variant="inline" label="Loading hosts…" className="px-4 py-3" />
          )}

          {hosts?.length === 0 && adding === null && (
            <BodyText as="div" className="px-4 py-3 !text-app-muted">
              No hosts yet. Add one, then run the agent on it with the command shown.
            </BodyText>
          )}

          {hosts?.map(h => (
            <Stack key={h.id} gap={2} className="px-4 py-2.5">
              {/* No wrap: the ⋮ menu stays at the right edge, even on phones. */}
              <Flex align="center" gap={3}>
                <StatusDot color={h.online ? (h.docker_connected ? 'success' : 'warning') : 'secondary'}
                  role="img" aria-label={h.online ? 'Online' : 'Offline'} />
                <Stack gap={0} className="min-w-0 flex-1">
                  {renaming?.id === h.id ? (
                    <Flex align="center" gap={2} wrap>
                      <Input aria-label={`New name for ${h.name}`} value={renaming.name} autoFocus
                        onChange={v => { setRenaming({ ...renaming, name: v }); setErrors({}) }}
                        onKeyDown={e => { if (e.key === 'Enter' && renaming.name.trim()) rename(); if (e.key === 'Escape') setRenaming(null) }}
                        invalid={!!errors.name} className={`${INPUT} max-w-xs`} />
                      <Button onClick={rename} disabled={!renaming.name.trim() || busy === `rename:${h.id}`} className={BTN_SM}>
                        <SaveIcon className="h-3.5 w-3.5 shrink-0" /> Save
                      </Button>
                      <Button variant="flat" onClick={() => setRenaming(null)} className={BTN_SM}>Cancel</Button>
                    </Flex>
                  ) : (
                    <Flex align="center" gap={2} wrap>
                      <BodyText as="span" className="font-semibold !text-app-strong">{h.name}</BodyText>
                      {h.is_local && <Badge color="secondary" badgeContent="this hub" />}
                      {(h.readonly || h.agent_readonly) && <Badge color="warning" badgeContent="read-only" />}
                      {!h.online && <Badge color="secondary" badgeContent="offline" />}
                    </Flex>
                  )}
                  {renaming?.id === h.id && errors.name && (
                    <HelperText role="alert" className="!text-[13px] !text-red-600 dark:!text-red-400">{errors.name}</HelperText>
                  )}
                  <HelperText as="div" className="break-words">
                    {h.online
                      ? `Connected · ${hostDetails(h)}`
                      : h.last_seen
                        ? `Last seen ${ago(h.last_seen)}${h.key_pinned || h.is_local ? '' : ' · waiting for an agent with the new token'}`
                        : 'Waiting for its agent to connect'}
                  </HelperText>
                  {h.agent_readonly && (
                    <HelperText as="div">The agent runs with AGENT_READONLY: it refuses updates whatever is set here.</HelperText>
                  )}
                </Stack>
                {renaming?.id !== h.id && (
                  <ActionMenu
                    label={`Actions for ${h.name}`}
                    trigger={<MoreVerticalIcon className="h-4 w-4 shrink-0" />}
                    variant="flat"
                    placement="bottom-end"
                    items={hostMenuItems(h)}
                  />
                )}
              </Flex>
            </Stack>
          ))}

          {adding !== null ? (
            <Stack gap={3} className="px-4 py-3">
              <Stack gap={1} className="max-w-sm">
                <Label htmlFor="host-name" className="!text-app-text">Host name</Label>
                <Input id="host-name" value={adding} placeholder="nas, vps-1, raspberry…" autoFocus
                  onChange={v => { setAdding(v); setErrors({}) }}
                  onKeyDown={e => { if (e.key === 'Enter' && adding.trim()) create() }}
                  invalid={!!errors.name} autoComplete="off" spellCheck={false} className={INPUT} />
                {errors.name && <HelperText role="alert" className="!text-[13px] !text-red-600 dark:!text-red-400">{errors.name}</HelperText>}
              </Stack>
              <Flex align="center" wrap gap={2}>
                <Button onClick={create} disabled={!adding.trim() || busy === 'create'} className={BTN}>
                  <ServerIcon className="h-4 w-4 shrink-0" /> {busy === 'create' ? 'Adding…' : 'Add host'}
                </Button>
                <Button variant="flat" onClick={() => setAdding(null)} className={BTN}>Cancel</Button>
              </Flex>
            </Stack>
          ) : hosts !== null && (
            <Stack gap={0} align="start" className="px-4 py-2.5">
              <Button variant="secondary" onClick={() => { setAdding(''); setErrors({}) }} className={BTN}>
                <PlusIcon className="h-4 w-4 shrink-0" /> Add host
              </Button>
            </Stack>
          )}
        </Stack>
      </Card>

      {enrolment && <EnrolmentDialog enrolment={enrolment} onClose={() => setEnrolment(null)} />}

      <ConfirmDialog
        open={confirm?.kind === 'rotate'}
        title={`New token for ${confirm?.host.name}?`}
        message={'The current token stops working and its agent is disconnected right away. Run the agent again with the new token (shown next) - any machine with it can enroll, so the host is ready for a reinstall.'}
        confirmLabel="Create new token"
        danger
        onConfirm={() => { const h = confirm.host; setConfirm(null); rotate(h) }}
        onCancel={() => setConfirm(null)}
      />
      <ConfirmDialog
        open={confirm?.kind === 'remove'}
        title={`Remove ${confirm?.host.name}?`}
        message={'DockRadar stops watching this host: its agent is disconnected and its containers, compose links and token are deleted. The containers themselves keep running. Remove the agent container from the host yourself.'}
        confirmLabel="Remove host"
        danger
        onConfirm={() => { const h = confirm.host; setConfirm(null); remove(h) }}
        onCancel={() => setConfirm(null)}
      />
    </Stack>
  )
}

/** Shows a new token once, with ready-to-paste install commands. */
function EnrolmentDialog({ enrolment: e, onClose }) {
  const [tab, setTab] = useState('docker_run')
  const install = e.install ?? {}
  const items = [
    { key: 'docker_run', label: 'docker run', content: <CodeDisplay code={install.docker_run ?? ''} language="bash" wrap /> },
    { key: 'compose_yaml', label: 'Compose', content: <CodeDisplay code={install.compose_yaml ?? ''} language="yaml" /> },
    { key: 'native', label: 'Without Docker', content: (
      <Stack gap={2}>
        <CodeDisplay code={install.native ?? ''} language="bash" wrap />
        <HelperText>Installs the agent binary as a systemd service (Linux).</HelperText>
      </Stack>
    ) },
  ]
  return (
    // Not dismissible by a stray click or Escape: the token is shown only once.
    <Modal size="xl" onClose={onClose} dismissible={false} ariaLabel={`Install the agent on ${e.host?.name}`}
      title={e.created ? `Add ${e.host?.name}: run the agent` : `New token for ${e.host?.name}`}
      footer={<><span className="flex-1" /><Button onClick={onClose} className={BTN}>Done</Button></>}>
      <Alert tone="warning" title="Copy this now.">
        The token is shown only once. If you lose it, create a new token for the host.
      </Alert>
      {(e.warnings ?? []).map(w => <Alert key={w} tone="warning"><span className="break-words">{w}</span></Alert>)}
      <BodyText>
        Run this on <strong>{e.host?.name}</strong>. The agent connects to <code>{e.hub_url}</code>; the host turns
        online here once it does. If that address isn’t reachable from the host, set <code>APP_URL</code> to the
        hub’s public address and copy the command again.
      </BodyText>
      <Tabs items={items} value={tab} onChange={setTab} />
      <Stack gap={1}>
        <HelperText as="div">Token: <code className="break-all">{e.token}</code></HelperText>
        <HelperText as="div">Hub key: <code className="break-all">{e.hub_key}</code></HelperText>
      </Stack>
    </Modal>
  )
}
