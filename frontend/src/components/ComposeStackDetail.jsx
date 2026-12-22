import { useCallback, useEffect, useState } from 'react'
import Alert from 'xedonium/Alert'
import BodyText from 'xedonium/BodyText'
import Button from 'xedonium/Button'
import Card from 'xedonium/Card'
import Chip from 'xedonium/Chip'
import Field from 'xedonium/Field'
import FileUpload from 'xedonium/FileUpload'
import Flex from 'xedonium/Flex'
import Grid from 'xedonium/Grid'
import HelperText from 'xedonium/HelperText'
import Label from 'xedonium/Label'
import AppLoader from './AppLoader'
import Select from 'xedonium/Select'
import Stack from 'xedonium/Stack'
import AlertTriangleIcon from 'xedonium/icons/AlertTriangle'
import CheckCircleIcon from 'xedonium/icons/CheckCircle'
import DownloadIcon from 'xedonium/icons/Download'
import EditIcon from 'xedonium/icons/Edit'
import FileCode2Icon from 'xedonium/icons/FileCode2'
import LinkIcon from 'xedonium/icons/Link'
import RotateCcwIcon from 'xedonium/icons/RotateCcw'
import ShieldCheckIcon from 'xedonium/icons/ShieldCheck'
import Trash2Icon from 'xedonium/icons/Trash2'
import UnlinkIcon from 'xedonium/icons/Unlink'
import XCircleIcon from 'xedonium/icons/XCircle'
import { composeApi } from '../api/client'
import ConfirmDialog from './ConfirmDialog'
import StatusDot from './StatusDot'

const ICON = 'h-3.5 w-3.5 shrink-0'
const ICON_BTN = '!p-1.5'

/** How a container came to use this stack, as a small pill. */
function ViaChip({ via, status }) {
  if (status === 'container_missing') return <Chip size="sm" tone="danger">container gone</Chip>
  if (status === 'conflict') return <Chip size="sm" tone="warning">several stacks match</Chip>
  if (via === 'manual') return <Chip size="sm" tone="info">linked</Chip>
  if (via === 'auto') return <Chip size="sm" tone="success">auto</Chip>
  if (via === 'labels') return <Chip size="sm">uses its own file</Chip>
  return null
}

const CHECK_KIND = {
  dotenv: '.env', env_file: 'env_file', bind_mount: 'mount', config: 'config', secret: 'secret',
  extends: 'extends', include: 'include',
}

/** Preflight result: the files the compose file needs, and whether it can run. */
function CheckResult({ check }) {
  if (!check) return null
  return (
    <Stack gap={2}>
      {check.errors.length > 0 && (
        <Alert tone="danger" title="Can't run on this host yet">
          <Stack gap={1}>{check.errors.map((e, i) => <span key={i} className="break-words">{e}</span>)}</Stack>
        </Alert>
      )}
      {check.warnings.length > 0 && (
        <Alert tone="warning">
          <Stack gap={1}>{check.warnings.map((w, i) => <span key={i} className="break-words">{w}</span>)}</Stack>
        </Alert>
      )}
      {check.ok && check.errors.length === 0 && (
        <Alert tone="success" icon={<CheckCircleIcon className="h-4 w-4 shrink-0" />}>
          Ready: paths resolve against <code>{check.project_dir}</code>.
        </Alert>
      )}
      {check.items.length > 0 && (
        <Flex wrap gap={1}>
          {check.items.map((it, i) => (
            <Chip key={i} size="sm" className="font-mono"
              tone={it.state === 'found' ? 'success' : it.state === 'blocked' || !it.optional ? 'danger' : 'warning'}
              title={[it.service && `service ${it.service}`, it.message].filter(Boolean).join(' - ') || undefined}>
              {CHECK_KIND[it.kind] || it.kind}: {it.path} {it.state === 'found' ? '✓' : '✗'}
            </Chip>
          ))}
        </Flex>
      )}
    </Stack>
  )
}

/** A titled block: the heading and its action share one row of fixed height, so sections line up. */
function Section({ title, action, children }) {
  return (
    <Stack gap={3} className="min-w-0">
      <Flex align="center" justify="between" gap={2} className="min-h-[38px] border-b border-app-border pb-2">
        <Label>{title}</Label>
        {action}
      </Flex>
      {children}
    </Stack>
  )
}

/**
 * One stored compose file as a stack: its settings (name, project, host,
 * project folder), companion files, preflight check, and which containers use
 * each of its services - matched automatically, linked by hand, or suggested.
 */
export default function ComposeStackDetail({ file, hosts, containers, labels, onChanged, onNotify, onEdit, onDownload, onDelete }) {
  const [links, setLinks] = useState(null)
  const [meta, setMeta] = useState({ label: file.label, project: file.project, host_id: file.host_id, project_dir: file.project_dir })
  const [saving, setSaving] = useState(false)
  const [check, setCheck] = useState(null)
  const [checking, setChecking] = useState(false)
  const [companionPath, setCompanionPath] = useState('')
  const [pickSvc, setPickSvc] = useState({})   // service -> container key chosen to link
  const [confirm, setConfirm] = useState(null)  // { title, message, label, run } waiting on a yes

  useEffect(() => {
    setMeta({ label: file.label, project: file.project, host_id: file.host_id, project_dir: file.project_dir })
  }, [file.label, file.project, file.host_id, file.project_dir])

  const loadLinks = useCallback(async () => {
    try { setLinks(await composeApi.links(file.file_id)) }
    catch (e) { onNotify(`Failed to load ${file.label}: ${e.message}`, true) }
  }, [file.file_id, file.label, onNotify])

  useEffect(() => { loadLinks() }, [loadLinks, file])

  const dirty = ['label', 'project', 'host_id', 'project_dir'].some(k => (meta[k] || '') !== (file[k] || ''))

  async function act(fn, ok) {
    try {
      await fn()
      if (ok) onNotify(ok)
      setCheck(null)
      await onChanged()   // a fresh `file` reloads the links (effect above)
    } catch (e) { onNotify(e.message, true) }
  }

  async function saveMeta(next = meta) {
    setSaving(true)
    await act(() => composeApi.patch(file.file_id, next), 'Stack settings saved.')
    setSaving(false)
  }

  async function runCheck() {
    setChecking(true)
    try { setCheck(await composeApi.check(file.file_id, file.host_id || undefined)) }
    catch (e) { onNotify(`Check failed: ${e.message}`, true) }
    finally { setChecking(false) }
  }

  async function addCompanions(files) {
    for (const f of files) {
      const path = (files.length === 1 && companionPath.trim()) || f.name
      // eslint-disable-next-line no-await-in-loop
      await act(async () => composeApi.putCompanion(file.file_id, path, await f.text()), `Saved ${path}.`)
    }
    setCompanionPath('')
  }

  const asContainer = (x) => ({ name: x.container_name, host_id: x.host_id })
  const linkTo = (x, service) => act(() => composeApi.associate(asContainer(x), file.file_id, service),
    `Linked ${x.container_name} → ${service}.`)
  const reset = (x, msg) => act(() => composeApi.resetLink(asContainer(x)), msg)

  // Destructive actions ask first.
  const confirmUnlink = (x) => setConfirm({
    title: `Unlink ${x.container_name}?`,
    message: (x.via === 'auto'
      ? `It won't be linked to ${file.label} automatically any more.`
      : `It will no longer be updated from ${file.label}.`) +
      `\nCompose updates then use its own compose file if DockRadar can read it; otherwise it has none.` +
      (x.via === 'auto' ? '\nYou can allow automatic linking again from this page.' : ''),
    label: 'Unlink',
    run: () => act(() => composeApi.disassociate(asContainer(x)), `${x.container_name} no longer uses ${file.label}.`),
  })
  const confirmRemoveLink = (x, why) => setConfirm({
    title: `Remove the link of ${x.container_name}?`,
    message: why,
    label: 'Remove link',
    run: () => reset(x, 'Link removed.'),
  })
  const confirmRemoveCompanion = (p) => setConfirm({
    title: `Remove ${p}?`,
    message: `The copy stored in DockRadar is deleted and can't be recovered. It's removed from the stack folder on the host at the next update.`,
    label: 'Remove',
    run: () => act(() => composeApi.deleteCompanion(file.file_id, p), `Removed ${p}.`),
  })

  const multiHost = hosts.length > 1
  const hostName = id => hosts.find(h => h.id === id)?.name || id
  const linkable = containers.filter(c => !file.host_id || c.host_id === file.host_id)
  const containerOptions = linkable.map(c => ({
    value: `${c.host_id}/${c.name}`,
    label: multiHost ? `${c.name} (${c.host_name})` : c.name,
  }))
  const issues = (links?.broken.length || 0) + (links?.services.reduce((n, s) =>
    n + s.containers.filter(x => x.status !== 'ok').length, 0) || 0)

  const title = (
    <Flex as="span" align="center" gap={2} className="w-full min-w-0">
      <FileCode2Icon className="h-4 w-4 shrink-0 text-app-soft" />
      <span className="min-w-0 truncate font-mono text-[13px]">{labels[file.file_id]}</span>
      <Chip size="sm" tone={file.matched > 0 ? 'success' : 'default'} className="shrink-0 tabular-nums">
        {file.matched} linked
      </Chip>
      {file.project
        ? <span className="hidden shrink-0 text-xs font-normal text-app-muted sm:inline">project {file.project}</span>
        : <Chip size="sm" tone="warning" className="shrink-0">no project</Chip>}
      {issues > 0 && <Chip size="sm" tone="danger" className="shrink-0">{issues} to fix</Chip>}
    </Flex>
  )

  return (
    <Card title={title} headingLevel={2}
      subtitle={`${file.services.length} service${file.services.length !== 1 ? 's' : ''} · ${file.filename}`}
      actions={<Flex align="center" gap={1}>
          <Button variant="flat" onClick={() => onEdit(file)} tooltip="Edit file content" aria-label={`Edit ${file.label}`} className={ICON_BTN}>
            <EditIcon className={ICON} />
          </Button>
          <Button variant="flat" onClick={() => onDownload(file)} tooltip="Download file" aria-label={`Download ${file.label}`} className={ICON_BTN}>
            <DownloadIcon className={ICON} />
          </Button>
          <Button variant="danger" onClick={() => onDelete(file)} tooltip="Delete stack" aria-label={`Delete ${file.label}`} className={ICON_BTN}>
            <Trash2Icon className={ICON} />
          </Button>
        </Flex>}>
      {/* Settings and files on the left, services on the right (one column on narrow screens). */}
      <Grid cols={1} gap={8} className="xl:!grid-cols-2">
      <Stack gap={6} className="min-w-0">
        <Section title="Stack" action={dirty && (
          <Flex gap={2}>
            <Button variant="secondary" onClick={() => setMeta({ label: file.label, project: file.project, host_id: file.host_id, project_dir: file.project_dir })}>
              Discard
            </Button>
            <Button onClick={() => saveMeta()} disabled={saving}>{saving ? 'Saving…' : 'Save'}</Button>
          </Flex>
        )}>
          {!file.project && file.suggested && (
            <Alert tone="info" title="Looks like a running project">
              <Flex align="center" gap={2} wrap>
                <span className="flex-1">
                  Project <code>{file.suggested.project}</code> on {hostName(file.suggested.host_id)} runs{' '}
                  {file.suggested.matches} of its services.
                </span>
                <Button onClick={() => saveMeta({ ...meta, project: file.suggested.project, host_id: file.suggested.host_id,
                  project_dir: meta.project_dir || file.suggested.project_dir })}>
                  Use it
                </Button>
              </Flex>
            </Alert>
          )}
          {/* Four equal fields; their hints sit together below so the rows stay even. */}
          <Grid cols={1} gap={3} className="sm:!grid-cols-2">
            <Field label="Name" value={meta.label} onChange={v => setMeta(m => ({ ...m, label: v }))} />
            <Field label="Compose project" value={meta.project} placeholder="e.g. myapp"
              onChange={v => setMeta(m => ({ ...m, project: v }))} />
            <Select label="Host" value={meta.host_id || ''} onChange={v => setMeta(m => ({ ...m, host_id: v }))}
              options={[{ value: '', label: 'Any host' }, ...hosts.map(h => ({ value: h.id, label: h.name }))]} />
            <Field label="Project folder" value={meta.project_dir} placeholder="/opt/stacks/myapp"
              onChange={v => setMeta(m => ({ ...m, project_dir: v }))} />
          </Grid>
          <HelperText>
            Containers of the compose project are linked automatically. The project folder is where{' '}
            <code>.env</code>, <code>env_file</code> and <code>./</code> paths live on the host; leave it empty to use
            uploaded files instead.
          </HelperText>
        </Section>

        <Section title="Files it needs" action={(
          <Button variant="secondary" onClick={runCheck} disabled={checking}
            tooltip="Check .env, env_file, mounts and config files resolve on the host">
            <ShieldCheckIcon className={ICON} />{checking ? 'Checking…' : 'Check'}
          </Button>
        )}>
          <CheckResult check={check} />
          {file.project_dir ? (
            <HelperText>
              Read from <code>{file.project_dir}</code> on the host.
              {file.companions.length > 0 && ' Uploaded files below are not used while a project folder is set.'}
            </HelperText>
          ) : (
            <HelperText>
              No project folder: upload <code>.env</code> and <code>env_file</code> files here (stored encrypted).
              Relative mounts such as <code>./data</code> need the project folder.
            </HelperText>
          )}
          {file.companions.length > 0 && (
            <Flex wrap gap={1}>
              {file.companions.map(p => (
                <Chip key={p} size="sm" className="font-mono" removeLabel={`Remove ${p}`}
                  onRemove={() => confirmRemoveCompanion(p)}>
                  {p}
                </Chip>
              ))}
            </Flex>
          )}
          <FileUpload label="Drop a .env or env_file here, or browse" clearOnSelect onChange={addCompanions} />
          <Field label="Save as (optional)" value={companionPath} placeholder="the file's own name, e.g. .env or config/app.env"
            onChange={setCompanionPath} />
        </Section>
      </Stack>

      <Section title="Services">
          {!links ? (
            <AppLoader variant="inline" label="Loading containers…" className="py-2" />
          ) : (
            <Stack gap={3}>
              {links.services.map(svc => (
                <Stack gap={2} key={svc.service} className="border border-app-border p-3">
                  <Flex align="baseline" gap={2} className="min-w-0">
                    <span className="font-mono text-[13px] font-semibold text-app-text">{svc.service}</span>
                    {svc.image && <span className="min-w-0 truncate font-mono text-xs text-app-muted">{svc.image}</span>}
                  </Flex>
                  {svc.containers.map(x => (
                    <Flex key={`${x.host_id}/${x.container_name}`} align="center" gap={2}
                      className="-mx-3 min-h-[36px] min-w-0 px-3 hover:bg-app-bg">
                      <StatusDot color={x.state === 'running' ? 'success' : 'secondary'} />
                      <span className="min-w-0 truncate text-sm text-app-text">{x.container_name}</span>
                      {multiHost && <span className="truncate text-xs text-app-muted">{x.host_name}</span>}
                      <ViaChip via={x.via} status={x.status} />
                      <Flex gap={1} className="ml-auto shrink-0">
                        {(x.via === 'labels' || x.status === 'conflict') && (
                          <Button variant="secondary" onClick={() => linkTo(x, svc.service)}
                            tooltip="Update it from this stack instead">
                            <LinkIcon className={ICON} />Use this stack
                          </Button>
                        )}
                        {x.status === 'container_missing' && (
                          <Button variant="flat" onClick={() => confirmRemoveLink(x, `The container no longer exists, so the link does nothing.`)} tooltip="Remove the link"
                            aria-label={`Remove link of ${x.container_name}`} className={ICON_BTN}>
                            <XCircleIcon className={ICON} />
                          </Button>
                        )}
                        {(x.via === 'manual' || x.via === 'auto') && x.status === 'ok' && (
                          <Button variant="flat" onClick={() => confirmUnlink(x)}
                            tooltip={x.via === 'auto' ? "Don't link it automatically" : 'Unlink'}
                            aria-label={`Unlink ${x.container_name}`} className={ICON_BTN}>
                            <UnlinkIcon className={ICON} />
                          </Button>
                        )}
                      </Flex>
                    </Flex>
                  ))}
                  {svc.containers.length === 0 && <HelperText>No container uses it.</HelperText>}
                  <Flex gap={2} align="center">
                    <Stack gap={0} className="min-w-0 flex-1">
                      <Select className="w-full" aria-label={`Container to link to ${svc.service}`}
                        placeholder="Link another container…" value={pickSvc[svc.service] || ''}
                        onChange={v => setPickSvc(p => ({ ...p, [svc.service]: v }))} options={containerOptions} />
                    </Stack>
                    <Button variant="secondary" disabled={!pickSvc[svc.service]}
                      onClick={() => {
                        const c = linkable.find(c => `${c.host_id}/${c.name}` === pickSvc[svc.service])
                        if (c) linkTo({ container_name: c.name, host_id: c.host_id }, svc.service)
                        setPickSvc(p => ({ ...p, [svc.service]: '' }))
                      }}>
                      <LinkIcon className={ICON} />Link
                    </Button>
                  </Flex>
                </Stack>
              ))}

              {links.suggestions.length > 0 && (
                <Alert tone="info" title="Same image, not linked">
                  <Stack gap={1}>
                    {links.suggestions.map(s => (
                      <Flex key={`${s.host_id}/${s.container_name}`} align="center" gap={2}>
                        <span className="flex-1 break-words">
                          <strong>{s.container_name}</strong> runs the image of <code>{s.service}</code>
                        </span>
                        <Button variant="secondary" onClick={() => linkTo(s, s.service)}>
                          <LinkIcon className={ICON} />Link
                        </Button>
                      </Flex>
                    ))}
                  </Stack>
                </Alert>
              )}

              {links.broken.length > 0 && (
                <Alert tone="danger" title="Links to removed services" icon={<AlertTriangleIcon className="h-4 w-4 shrink-0" />}>
                  <Stack gap={1}>
                    {links.broken.map(b => (
                      <Flex key={`${b.host_id}/${b.container_name}`} align="center" gap={2} wrap>
                        <span className="flex-1 break-words">
                          <strong>{b.container_name}</strong> → <code>{b.service_name}</code> is no longer in the file
                        </span>
                        <Select aria-label={`Relink ${b.container_name}`} placeholder="relink to…" value=""
                          onChange={v => linkTo(b, v)} options={file.services.map(s => ({ value: s, label: s }))} />
                        <Button variant="flat" onClick={() => confirmRemoveLink(b, `Service ${b.service_name} is no longer in the file. After this, ${b.container_name} is matched automatically again, if it matches.`)} tooltip="Remove the link"
                          aria-label={`Remove link of ${b.container_name}`} className={ICON_BTN}>
                          <XCircleIcon className={ICON} />
                        </Button>
                      </Flex>
                    ))}
                  </Stack>
                </Alert>
              )}

              {links.excluded.length > 0 && (
                <Stack gap={1}>
                  <HelperText>Not linked automatically:</HelperText>
                  <Flex wrap gap={1}>
                    {links.excluded.map(x => (
                      <Chip key={`${x.host_id}/${x.container_name}`} size="sm"
                        leading={<RotateCcwIcon className="h-3 w-3 shrink-0" />}
                        onClick={() => reset(x, `${x.container_name} is matched automatically again.`)}
                        title="Allow automatic linking again">
                        {x.container_name}
                      </Chip>
                    ))}
                  </Flex>
                </Stack>
              )}
            </Stack>
          )}
          {links && links.services.length === 0 && <BodyText className="!text-app-muted">The file defines no services.</BodyText>}
      </Section>
      </Grid>
      <ConfirmDialog open={!!confirm} title={confirm?.title} message={confirm?.message}
        confirmLabel={confirm?.label} danger
        onConfirm={() => { const run = confirm.run; setConfirm(null); run() }}
        onCancel={() => setConfirm(null)} />
    </Card>
  )
}
