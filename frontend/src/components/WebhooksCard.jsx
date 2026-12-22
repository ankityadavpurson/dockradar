import { useCallback, useEffect, useMemo, useState } from 'react'
import ActionMenu from 'xedonium/ActionMenu'
import Alert from 'xedonium/Alert'
import Badge from 'xedonium/Badge'
import BodyText from 'xedonium/BodyText'
import Button from 'xedonium/Button'
import Card from 'xedonium/Card'
import CodeDisplay from 'xedonium/CodeDisplay'
import Flex from 'xedonium/Flex'
import HelperText from 'xedonium/HelperText'
import Input from 'xedonium/Input'
import Label from 'xedonium/Label'
import AppLoader from './AppLoader'
import SearchSelect from 'xedonium/SearchSelect'
import Stack from 'xedonium/Stack'
import Tabs from 'xedonium/Tabs'
import MoreVerticalIcon from 'xedonium/icons/MoreVertical'
import PlusIcon from 'xedonium/icons/Plus'
import RotateCwIcon from 'xedonium/icons/RotateCw'
import Trash2Icon from 'xedonium/icons/Trash2'
import ZapIcon from 'xedonium/icons/Zap'
import { webhooksApi } from '../api/client'
import ConfirmDialog from './ConfirmDialog'
import Modal from './Modal'
import { BTN, INPUT } from './compact'

/** "3 min ago" for a timestamp, or "never". */
function ago(iso) {
  if (!iso) return 'never'
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000)
  if (s < 60) return 'just now'
  if (s < 3600) return `${Math.floor(s / 60)} min ago`
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`
  return new Date(iso).toLocaleString()
}

// How the last trigger went, as the hub records it.
const RESULT = {
  'started':       { color: 'info',    label: 'started' },
  'ok':            { color: 'success', label: 'updated' },
  'failed':        { color: 'danger',  label: 'failed' },
  'busy':          { color: 'warning', label: 'busy' },
  'no containers': { color: 'warning', label: 'no containers' },
  'rejected':      { color: 'warning', label: 'rejected' },
}

const imageLabel = w => (w.tag ? `${w.image}:${w.tag}` : w.image)

/**
 * Settings → Webhooks: URLs other apps and CI pipelines call to update the
 * containers running one image. Creating a webhook (or rotating its token)
 * shows the token once, with ready-to-paste calls. Saved immediately.
 */
export default function WebhooksCard({ notify, containers = [] }) {
  const [hooks, setHooks] = useState(null)
  const [loadError, setLoadError] = useState(null)
  const [adding, setAdding] = useState(null)       // { name, image } | null
  const [errors, setErrors] = useState({})
  const [busy, setBusy] = useState(null)
  const [secret, setSecret] = useState(null)       // answer of create / rotate-token
  const [confirm, setConfirm] = useState(null)     // { kind: 'remove' | 'rotate', hook }
  const [imageQuery, setImageQuery] = useState('')  // typed in the image field

  const load = useCallback(async () => {
    setLoadError(null)
    try {
      setHooks((await webhooksApi.list()).webhooks)
    } catch (e) {
      setLoadError(e.message)
    }
  }, [])

  useEffect(() => {
    load()
    const t = setInterval(load, 30_000) // last triggered
    return () => clearInterval(t)
  }, [load])

  // Images of the current containers, offered while typing.
  const suggestions = useMemo(() => {
    const set = new Set()
    for (const c of containers) {
      if (!c.repository || c.tag?.startsWith('sha256:')) continue
      set.add(c.repository)
      if (c.tag) set.add(`${c.repository}:${c.tag}`)
    }
    return [...set].sort()
  }, [containers])

  // What was typed is an option too: the image may not run here yet.
  const imageOptions = useMemo(() => {
    const vals = [...suggestions]
    for (const v of [adding?.image, imageQuery]) if (v && !vals.includes(v)) vals.unshift(v)
    return vals.map(v => ({ value: v, label: v }))
  }, [suggestions, adding?.image, imageQuery])

  // Typing is enough: what was typed becomes the image. Closing the list
  // reports an empty search, which keeps the image as it is.
  function onImageSearch(q) {
    const v = q.trim()
    setImageQuery(v)
    if (v) { setAdding(a => a && { ...a, image: v }); setErrors({}) }
  }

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
    } catch (e) {
      handleError(e)
    } finally {
      setBusy(null)
    }
  }

  const create = () => run('create', async () => {
    const res = await webhooksApi.create(adding.name.trim(), adding.image.trim())
    setAdding(null)
    setSecret({ ...res, created: true })
  })

  const rotate = w => run(`rotate:${w.id}`, async () => {
    setSecret({ ...(await webhooksApi.rotateToken(w.id)), created: false })
  })

  const remove = w => run(`remove:${w.id}`, async () => {
    await webhooksApi.remove(w.id)
    notify?.(`Webhook ${w.name} removed.`, 'success')
  })

  const menuItems = w => [
    {
      key: 'rotate',
      label: 'New token',
      description: 'The current URL and token stop working',
      icon: <RotateCwIcon />,
      hasDialog: true,
      disabled: busy === `rotate:${w.id}`,
      onClick: () => setConfirm({ kind: 'rotate', hook: w }),
    },
    {
      key: 'remove',
      label: 'Remove webhook',
      icon: <Trash2Icon />,
      tone: 'danger',
      hasDialog: true,
      disabled: busy === `remove:${w.id}`,
      onClick: () => setConfirm({ kind: 'remove', hook: w }),
    },
  ]

  const matching = w => containers.filter(c =>
    (c.repository === w.image || c.repository === w.repository) && (!w.tag || c.tag === w.tag)).length

  const canCreate = adding && adding.name.trim() && adding.image.trim() && busy !== 'create'

  return (
    <Stack gap={0} id="webhooks-card" className="scroll-mt-4">
      <Card
        title={<span className='font-bold text-lg'>Webhooks</span>}
        headingLevel={2}
        padded={false}
        className="overflow-hidden"
        subtitle="Trigger image updates from other apps or services with a webhook URL. Each webhook updates only its own image. Saved immediately."
      >
        <Stack gap={0} className="divide-y divide-app-border">
          {loadError && (
            <Stack gap={0} className="px-4 py-3">
              <Alert tone="danger"><span className="break-words">Couldn’t load webhooks: {loadError}</span></Alert>
            </Stack>
          )}

          {hooks === null && !loadError && (
            <AppLoader variant="inline" label="Loading webhooks…" className="px-4 py-3" />
          )}

          {hooks?.length === 0 && adding === null && (
            <BodyText as="div" className="px-4 py-3 !text-app-muted">
              No webhooks yet. Add one for an image, then call its URL from your pipeline after pushing the image.
            </BodyText>
          )}

          {hooks?.map(w => {
            const result = RESULT[w.last_result]
            const n = matching(w)
            return (
              <Flex key={w.id} align="center" gap={3} className="px-4 py-2.5">
                <ZapIcon className="h-4 w-4 shrink-0 text-app-muted" aria-hidden="true" />
                <Stack gap={0} className="min-w-0 flex-1">
                  <Flex align="center" gap={2} wrap>
                    <BodyText as="span" className="font-semibold !text-app-strong">{w.name}</BodyText>
                    <code className="text-[13px] break-all">{imageLabel(w)}</code>
                  </Flex>
                  <HelperText as="div" className="break-words">
                    {n === 0 ? 'No container runs this image now' : `${n} container${n === 1 ? '' : 's'}`}
                    {' · '}Last triggered {ago(w.last_triggered_at)}
                    {result && <> · <Badge color={result.color} badgeContent={result.label} /></>}
                  </HelperText>
                </Stack>
                <ActionMenu
                  label={`Actions for ${w.name}`}
                  trigger={<MoreVerticalIcon className="h-4 w-4 shrink-0" />}
                  variant="flat"
                  placement="bottom-end"
                  items={menuItems(w)}
                />
              </Flex>
            )
          })}

          {adding !== null ? (
            <Stack gap={3} className="px-4 py-3">
              <Flex gap={3} wrap>
                <Stack gap={1} className="w-full max-w-[14rem]">
                  <Label htmlFor="webhook-name" className="!text-app-text">Name</Label>
                  <Input id="webhook-name" value={adding.name} placeholder="Deploy my-app" autoFocus
                    onChange={v => { setAdding({ ...adding, name: v }); setErrors({}) }}
                    onKeyDown={e => { if (e.key === 'Enter' && canCreate) create() }}
                    invalid={!!errors.name} autoComplete="off" className={INPUT} />
                  {errors.name && <HelperText role="alert" className="!text-[13px] !text-red-600 dark:!text-red-400">{errors.name}</HelperText>}
                </Stack>
                <Stack gap={1} className="w-full max-w-sm">
                  <Label htmlFor="webhook-image" className="!text-app-text">Image</Label>
                  <SearchSelect id="webhook-image" value={adding.image} options={imageOptions}
                    placeholder="ghcr.io/owner/app or nginx:latest" emptyText="Type an image name"
                    onSearch={onImageSearch}
                    onChange={v => { setAdding({ ...adding, image: v }); setErrors({}) }} />
                  {errors.image
                    ? <HelperText role="alert" className="!text-[13px] !text-red-600 dark:!text-red-400">{errors.image}</HelperText>
                    : <HelperText>With a tag, only containers on that tag are updated.</HelperText>}
                </Stack>
              </Flex>
              <Flex align="center" wrap gap={2}>
                <Button onClick={create} disabled={!canCreate} className={BTN}>
                  <ZapIcon className="h-4 w-4 shrink-0" /> {busy === 'create' ? 'Adding…' : 'Add webhook'}
                </Button>
                <Button variant="flat" onClick={() => setAdding(null)} className={BTN}>Cancel</Button>
              </Flex>
            </Stack>
          ) : hooks !== null && (
            <Stack gap={0} align="start" className="px-4 py-2.5">
              <Button variant="secondary" onClick={() => { setAdding({ name: '', image: '' }); setImageQuery(''); setErrors({}) }} className={BTN}>
                <PlusIcon className="h-4 w-4 shrink-0" /> Add webhook
              </Button>
            </Stack>
          )}
        </Stack>
      </Card>

      {secret && <SecretDialog secret={secret} onClose={() => setSecret(null)} />}

      <ConfirmDialog
        open={confirm?.kind === 'rotate'}
        title={`New token for ${confirm?.hook.name}?`}
        message={'The current token and URL stop working right away. Update your pipeline with the new token (shown next).'}
        confirmLabel="Create new token"
        danger
        onConfirm={() => { const w = confirm.hook; setConfirm(null); rotate(w) }}
        onCancel={() => setConfirm(null)}
      />
      <ConfirmDialog
        open={confirm?.kind === 'remove'}
        title={`Remove ${confirm?.hook.name}?`}
        message={'Its token and URL stop working right away. Pipelines that call it will get 401 errors.'}
        confirmLabel="Remove webhook"
        danger
        onConfirm={() => { const w = confirm.hook; setConfirm(null); remove(w) }}
        onCancel={() => setConfirm(null)}
      />
    </Stack>
  )
}

/** Shows a webhook's new token once, with ready-to-paste calls. */
function SecretDialog({ secret: s, onClose }) {
  const [tab, setTab] = useState('curl')
  const w = s.webhook ?? {}
  const items = [
    { key: 'curl', label: 'curl', content: (
      <Stack gap={2}>
        <CodeDisplay code={s.examples?.curl ?? ''} language="bash" wrap />
        <HelperText>
          <code>?wait=true</code> waits for the updates and fails (HTTP 500) if one fails. Leave it out to start them
          in the background (HTTP 202).
        </HelperText>
      </Stack>
    ) },
    { key: 'actions', label: 'GitHub Actions', content: (
      <Stack gap={2}>
        <CodeDisplay code={s.examples?.github_actions ?? ''} language="yaml" />
        <HelperText>
          Save the token as the repository secret <code>DOCKRADAR_WEBHOOK_TOKEN</code>, and add this step after the
          one that pushes the image.
        </HelperText>
      </Stack>
    ) },
  ]
  return (
    // Not dismissible by a stray click or Escape: the token is shown only once.
    <Modal size="xl" onClose={onClose} dismissible={false} ariaLabel={`Webhook ${w.name}`}
      title={s.created ? `Webhook ${w.name} added` : `New token for ${w.name}`}
      footer={<><span className="flex-1" /><Button onClick={onClose} className={BTN}>Done</Button></>}>
      <Alert tone="warning" title="Copy this now.">
        The token is shown only once. If you lose it, create a new token for the webhook.
      </Alert>
      {(s.warnings ?? []).map(m => <Alert key={m} tone="warning"><span className="break-words">{m}</span></Alert>)}
      <BodyText>
        A POST to this webhook updates every container running <code>{imageLabel(w)}</code>: each one pulls the
        tag it already runs again, through its compose project when it has one. Read-only hosts are skipped.
      </BodyText>
      <Tabs items={items} value={tab} onChange={setTab} />
      <CodeDisplay title="Token" code={s.token ?? ''} wrap />
    </Modal>
  )
}
