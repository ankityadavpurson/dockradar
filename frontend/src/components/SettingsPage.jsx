import { useCallback, useEffect, useMemo, useState } from 'react'
import Alert from 'xedonium/Alert'
import ArrowLeftIcon from 'xedonium/icons/ArrowLeft'
import Button from 'xedonium/Button'
import Card from 'xedonium/Card'
import Container from 'xedonium/Container'
import Chip from 'xedonium/Chip'
import HelperText from 'xedonium/HelperText'
import Input from 'xedonium/Input'
import KeyIcon from 'xedonium/icons/Key'
import Label from 'xedonium/Label'
import NumberField from 'xedonium/NumberField'
import PageHeader from 'xedonium/PageHeader'
import PasswordInput from 'xedonium/PasswordInput'
import RotateCcwIcon from 'xedonium/icons/RotateCcw'
import SaveIcon from 'xedonium/icons/Save'
import SendIcon from 'xedonium/icons/Send'
import Switch from 'xedonium/Switch'
import Tabs from 'xedonium/Tabs'
import TextArea from 'xedonium/TextArea'
import useLeaveWarning from 'xedonium/hooks/useLeaveWarning'
import Flex from 'xedonium/Flex'
import Grid from 'xedonium/Grid'
import Stack from 'xedonium/Stack'
import radarLoader from '../../assets/radar-loader.svg'
import { setApiKey, settingsApi } from '../api/client'
import AboutCard from './AboutCard'
import HostsCard from './HostsCard'
import RegistriesCard from './RegistriesCard'
import StatusDot from './StatusDot'
import WebhooksCard from './WebhooksCard'
import { BTN, BTN_SM, ICON, INPUT } from './compact'
import BodyText from 'xedonium/BodyText'
import Loader from 'xedonium/Loader'

const GROUPS = [
  { id: 'scanning', title: 'Scanning',
    subtitle: 'How often DockRadar checks for new images, and which containers it watches.' },
  { id: 'email', title: 'Email',
    subtitle: 'Get an email when image updates are found.' },
  { id: 'security', title: 'Security',
    subtitle: 'Protect the API when DockRadar can be reached from other devices.' },
  { id: 'server', title: 'Server',
    subtitle: 'Read when DockRadar starts, so they can\'t be changed here.' },
]

// Tab order: the editable groups, then hosts, registries and webhooks, then Server.
const TABS = [
  { id: 'scanning', title: 'Scanning' },
  { id: 'email', title: 'Email' },
  { id: 'security', title: 'Security' },
  { id: 'hosts', title: 'Hosts' },
  { id: 'registries', title: 'Registries' },
  { id: 'webhooks', title: 'Webhooks' },
  { id: 'server', title: 'Server' },
  { id: 'about', title: 'About' },
]

const SOURCE_LABEL = { saved: 'Saved here', env: 'From env file', default: 'Default' }

/** Names of a list setting: the hub stores them comma-separated; the UI edits one per line. */
const listItems = text => (text ?? '').split(/[,\r\n]/).map(s => s.trim()).filter(Boolean)

function fmt(value, kind) {
  if (value === null || value === undefined || value === '') return '(blank)'
  if (kind === 'bool') return value ? 'On' : 'Off'
  return String(value)
}

function randomKey() {
  const bytes = new Uint8Array(24)
  crypto.getRandomValues(bytes)
  return Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('')
}

/**
 * Settings page: edits the values in COMPOSE_DIR/settings.json, which take
 * priority over the env file. Everything except the Server group applies
 * immediately on the backend - no restart.
 */
export default function SettingsPage({ onBack, onSaved, onTestEmail, notify, onDirtyChange, registryPrefill, onCredentialsSaved, onHostsChanged, containers }) {
  const [data, setData]       = useState(null)
  const [loadError, setLoadError] = useState(null)
  const [drafts, setDrafts]   = useState({})        // key → new value (secret: string, or null = remove)
  const [resets, setResets]   = useState(new Set()) // keys to stop overriding
  const [errors, setErrors]   = useState({})        // key → message from the server
  const [saving, setSaving]   = useState(false)
  const [testing, setTesting] = useState(false)
  // "Add credentials" from a scan error lands on the Registries tab.
  const [tab, setTab]         = useState(registryPrefill ? 'registries' : 'scanning')

  useEffect(() => { if (registryPrefill) setTab('registries') }, [registryPrefill])

  const load = useCallback(async () => {
    setLoadError(null)
    try {
      setData(await settingsApi.get())
    } catch (e) {
      setLoadError(e.message)
    }
  }, [])

  useEffect(() => { load() }, [load])

  const changeCount = Object.keys(drafts).length + resets.size
  const dirty = changeCount > 0
  useLeaveWarning(dirty)
  useEffect(() => { onDirtyChange?.(dirty) }, [dirty, onDirtyChange])
  useEffect(() => () => onDirtyChange?.(false), [onDirtyChange])

  const byGroup = useMemo(() => {
    const map = {}
    for (const s of data?.settings ?? []) (map[s.group] ??= []).push(s)
    return map
  }, [data])

  const emailDirty = (byGroup.email ?? []).some(s => s.key in drafts || resets.has(s.key))

  // Per tab: unsaved changes and fields the server rejected (shown as a dot).
  const groupState = id => {
    const items = byGroup[id] ?? []
    return {
      changed: items.some(s => s.key in drafts || resets.has(s.key)),
      invalid: items.some(s => s.key in errors),
    }
  }

  // ── Editing helpers ─────────────────────────────────────────────────────────
  function clearError(key) {
    setErrors(prev => {
      if (!(key in prev)) return prev
      const next = { ...prev }
      delete next[key]
      return next
    })
  }

  function setValue(item, value) {
    clearError(item.key)
    setResets(prev => {
      if (!prev.has(item.key)) return prev
      const next = new Set(prev)
      next.delete(item.key)
      return next
    })
    setDrafts(prev => {
      const next = { ...prev }
      const unchanged = item.kind === 'secret' ? value === ''
        : item.kind === 'list' ? listItems(value).join(', ') === listItems(item.value).join(', ')
        : value === item.value
      if (unchanged) delete next[item.key]
      else next[item.key] = value
      return next
    })
  }

  function undo(key) {
    clearError(key)
    setDrafts(prev => { const next = { ...prev }; delete next[key]; return next })
    setResets(prev => { const next = new Set(prev); next.delete(key); return next })
  }

  function reset(key) {
    clearError(key)
    setDrafts(prev => { const next = { ...prev }; delete next[key]; return next })
    setResets(prev => new Set(prev).add(key))
  }

  function discard() {
    setDrafts({})
    setResets(new Set())
    setErrors({})
  }

  // ── Save ────────────────────────────────────────────────────────────────────
  async function save() {
    if (!dirty || saving) return
    setSaving(true)
    const values = {}
    for (const [key, value] of Object.entries(drafts)) values[key] = value === null ? '' : value
    try {
      const res = await settingsApi.save(values, [...resets])
      // Keep this browser's key in step with the server so it isn't locked out.
      if ('API_KEY' in drafts) setApiKey(drafts.API_KEY || '')
      if (resets.has('API_KEY')) {
        const apiKey = res.settings.find(s => s.key === 'API_KEY')
        if (apiKey?.is_set) {
          notify?.("The API key now comes from the env file. DockRadar will ask for it if this browser's key no longer matches.", 'warning')
        } else {
          setApiKey('')
        }
      }
      setData(res)
      discard()
      notify?.(res.changed.length ? 'Settings saved.' : 'Saved - nothing changed.', 'success')
      onSaved?.(res.changed)
    } catch (e) {
      if (e.status === 422 && e.detail?.errors) {
        setErrors(e.detail.errors)
        // Show the first tab with a field to fix.
        const bad = GROUPS.find(g => (byGroup[g.id] ?? []).some(s => s.key in e.detail.errors))
        if (bad) setTab(bad.id)
        notify?.('Some settings need fixing.', 'error')
      } else {
        notify?.(e.message, 'error')
      }
    } finally {
      setSaving(false)
    }
  }

  async function testEmail() {
    if (!onTestEmail || testing) return
    setTesting(true)
    try { await onTestEmail() } finally { setTesting(false) }
  }

  // ── Render ──────────────────────────────────────────────────────────────────
  if (!data) {
    return (
      <Stack align="center" justify="center" gap={4} className="py-24 text-sm text-app-muted">
        {loadError ? (
          <>
            <Alert tone="danger" className="w-full max-w-lg">
              <span className="break-words">Couldn't load settings: {loadError}</span>
            </Alert>
            <Button variant="secondary" onClick={load} className={BTN}>Try again</Button>
          </>
        ) : (
          <Loader variant="stacked" icon={radarLoader} iconMotion="none" label="Loading settings…"
            className="[&_img]:!h-16 [&_img]:!w-16" />
        )}
      </Stack>
    )
  }

  const envFile = data.env_file

  const groupCard = group => {
    const items = byGroup[group.id]
    if (!items?.length) return null
    const readOnly = group.id === 'server'
    // The tab names the group, so the card has no title; its description sits above it.
    return (
      <Stack gap={2}>
      <HelperText className="!text-[13px]">
        {group.subtitle}
        {readOnly && <> Change them in {envFile ? <code className="break-all">{envFile}</code> : <>your <code>.env</code> file (or <code>docker-compose.yml</code>)</>} and restart.</>}
      </HelperText>
      <Card
        padded={false}
        className="overflow-hidden"
        footer={group.id === 'email' && onTestEmail ? (
          <TestEmailFooter
            recipient={items.find(s => s.key === 'EMAIL_TO')?.value}
            dirty={emailDirty}
            testing={testing}
            onTest={testEmail}
          />
        ) : undefined}
      >
        <Stack gap={0} className="divide-y divide-app-border">
          {items.map(item => readOnly
            ? <ReadOnlyRow key={item.key} item={item} />
            : (
              <SettingRow
                key={item.key}
                item={item}
                draft={drafts[item.key]}
                hasDraft={item.key in drafts}
                pendingReset={resets.has(item.key)}
                error={errors[item.key]}
                onChange={v => setValue(item, v)}
                onUndo={() => undo(item.key)}
                onReset={() => reset(item.key)}
              />
            ))}
        </Stack>
      </Card>
      </Stack>
    )
  }

  const panel = id => {
    if (id === 'hosts') return <HostsCard notify={notify} onChanged={onHostsChanged} />
    if (id === 'registries') {
      return <RegistriesCard prefill={registryPrefill} notify={notify} onSaved={onCredentialsSaved} containers={containers} />
    }
    if (id === 'about') return <AboutCard />
    if (id === 'webhooks') return <WebhooksCard notify={notify} containers={containers} />
    return groupCard(GROUPS.find(g => g.id === id))
  }

  const tabItems = TABS
    .filter(t => t.id === 'hosts' || t.id === 'registries' || t.id === 'webhooks' || t.id === 'about' || byGroup[t.id]?.length)
    .map(t => {
      const { changed, invalid } = groupState(t.id)
      return {
        key: t.id,
        label: (
          <span className="inline-flex items-center gap-1.5"
            title={invalid ? 'Has a value to fix' : changed ? 'Has unsaved changes' : undefined}>
            {t.title}
            {(changed || invalid) && <StatusDot color={invalid ? 'danger' : 'warning'} />}
          </span>
        ),
        content: <Stack gap={0} className="pt-3">{panel(t.id)}</Stack>,
      }
    })

  return (
    <>
    {/* PageHeader brings its own bottom margin, so it sits outside the Stack's gap. */}
    <PageHeader title="Settings" subtitle="Changes apply as soon as you save, without a restart.">
      <Button variant="flat" onClick={onBack} className={BTN}>
        <ArrowLeftIcon className={ICON} />
        Dashboard
      </Button>
    </PageHeader>

    <Stack gap={3}>
      <Alert tone="info">
        Values saved here take priority over the env file; use <strong>Reset</strong> on a
        setting to follow the env file again.
      </Alert>

      <Tabs items={tabItems} value={tab} onChange={setTab} />

      <HelperText>
        Saved settings are stored in <code className="break-all">{data.store_path}</code>.
      </HelperText>

      {/* Save bar - covers every tab and stays on the window's bottom edge,
          however short the tab is (App pads the page so nothing hides under it). */}
      <Stack gap={0} className="fixed inset-x-0 bottom-0 z-30 border-t border-app-border bg-app-bg/95 backdrop-blur">
        <Container maxWidth="max-w-[1400px]" className="py-2">
        <Flex align="center" gap={2}>
          <span className="mr-auto text-xs text-app-muted" aria-live="polite">
            {dirty ? `${changeCount} unsaved` : <>No<span className="hidden sm:inline"> unsaved</span> changes</>}
          </span>
          <Button variant="secondary" onClick={discard} disabled={!dirty || saving} className={`${BTN} whitespace-nowrap`}>Discard</Button>
          <Button onClick={save} disabled={!dirty || saving} className={`${BTN} whitespace-nowrap`}>
            <SaveIcon className={ICON} />
            {saving ? 'Saving…' : 'Save changes'}
          </Button>
        </Flex>
        </Container>
      </Stack>
    </Stack>
    </>
  )
}

// ── Email test footer ─────────────────────────────────────────────────────────

function TestEmailFooter({ recipient, dirty, testing, onTest }) {
  const note = dirty
    ? 'Save your changes first to test them.'
    : recipient
      ? <>Sends a test email to <span className="break-all font-mono text-app-text">{recipient}</span> using the saved settings.</>
      : 'Add a recipient and save to send a test email.'
  // Same two columns as the setting rows: text on the left, the button under the inputs.
  return (
    <Grid cols={1} responsive={false} gap={2}
      className="items-center py-1 md:grid-cols-[minmax(0,2fr)_minmax(0,3fr)] md:gap-6">
      <Stack gap={0} className="min-w-0">
        <Label className="!text-app-text">Test email</Label>
        <HelperText className="mt-1 !text-[13px] leading-relaxed">{note}</HelperText>
      </Stack>
      <Stack gap={0} align="start">
        <Button variant="secondary" onClick={onTest} disabled={testing || dirty || !recipient} className={BTN}>
          <SendIcon className={ICON} />
          {testing ? 'Sending…' : 'Send test email'}
        </Button>
      </Stack>
    </Grid>
  )
}

// ── Rows ──────────────────────────────────────────────────────────────────────

function RowShell({ item, children }) {
  const id = `setting-${item.key}`
  return (
    <Grid cols={1} responsive={false} gap={2} className="px-4 py-3 md:grid-cols-[minmax(0,2fr)_minmax(0,3fr)] md:gap-6">
      <SettingInfo item={item} htmlFor={id} />
      <Stack gap={1} className="min-w-0 max-w-2xl">{children}</Stack>
    </Grid>
  )
}

/** Left column of a row: name (as the field's label), env key and help. */
function SettingInfo({ item, htmlFor }) {
  return (
    <Stack gap={0} className="min-w-0">
      <Label htmlFor={htmlFor} id={htmlFor ? `${htmlFor}-label` : undefined} className="!text-app-text">
        {item.label}
      </Label>
      <HelperText as="div" className="font-mono !text-[11px]">{item.key}</HelperText>
      {item.help && <HelperText className="mt-1 !text-[13px] leading-relaxed">{item.help}</HelperText>}
    </Stack>
  )
}

function SourceTag({ source, pending }) {
  const tone = pending ? 'warning' : source === 'saved' ? 'info' : 'default'
  return (
    <Chip size="sm" tone={tone}>
      {pending ? 'Unsaved' : SOURCE_LABEL[source] ?? source}
    </Chip>
  )
}

function SettingRow({ item, draft, hasDraft, pendingReset, error, onChange, onUndo, onReset }) {
  const id = `setting-${item.key}`
  const isSecret = item.kind === 'secret'
  const value = hasDraft ? draft : pendingReset ? item.fallback : item.value
  const pending = hasDraft || pendingReset
  const fallbackLabel = item.fallback_source === 'env' ? 'env file value' : 'default'

  let control
  if (item.kind === 'int') {
    // The width cap goes on a wrapper: NumberField's className styles only the
    // input, not its minus / plus buttons.
    control = (
      <Stack gap={0} className="w-40 max-w-full">
        <NumberField id={id} value={value ?? null} onChange={onChange}
          min={item.min ?? undefined} max={item.max ?? undefined}
          aria-invalid={!!error} className={`${INPUT} w-full`} />
      </Stack>
    )
  } else if (item.kind === 'list') {
    // One name per line; saved values (comma-separated) are shown that way too.
    const text = hasDraft ? (draft ?? '') : listItems(value).join('\n')
    control = (
      <TextArea id={id} value={text} onChange={onChange} rows={Math.min(Math.max(listItems(text).length + 1, 3), 10)}
        placeholder={(item.placeholder || '').split(/\s*,\s*/).filter(Boolean).join('\n') || undefined}
        aria-invalid={!!error} autoComplete="off" spellCheck={false} className="!text-[13px] font-mono focus:!ring-0" />
    )
  } else if (item.kind === 'bool') {
    control = (
      <Switch id={id} checked={!!value} onChange={onChange}
        aria-labelledby={`${id}-label`} label={value ? 'On' : 'Off'} />
    )
  } else if (isSecret) {
    const removing = hasDraft && draft === null
    const placeholder = removing ? 'Will be removed when you save'
      : item.is_set ? '•••••••• saved - type to replace' : 'Not set'
    control = (
      <Flex align="center" wrap gap={2}>
        <Stack gap={0} className="min-w-0 flex-1 basis-56">
          <PasswordInput id={id} value={removing ? '' : (draft ?? '')} onChange={onChange}
            placeholder={placeholder} autoComplete="new-password" aria-invalid={!!error} className={INPUT} />
        </Stack>
        {item.key === 'API_KEY' && (
          <Button variant="flat" onClick={() => onChange(randomKey())} className={BTN}
            tooltip="Fill in a random 48-character key">
            <KeyIcon className={ICON} /> Generate
          </Button>
        )}
        {item.is_set && !removing && (
          <Button variant="flat" onClick={() => onChange(null)} className={BTN}>Remove</Button>
        )}
      </Flex>
    )
  } else {
    control = (
      <Input id={id} value={value ?? ''} onChange={onChange} placeholder={item.placeholder || undefined}
        invalid={!!error} autoComplete="off" spellCheck={false} className={INPUT}
        inputMode={item.kind === 'email' ? 'email' : item.kind === 'url' ? 'url' : undefined} />
    )
  }

  return (
    <RowShell item={item}>
      {control}
      {error && <HelperText role="alert" className="!text-[13px] !text-red-600 dark:!text-red-400">{error}</HelperText>}
      <Flex align="center" wrap gap={1} className="gap-x-3 text-xs text-app-muted">
        <SourceTag source={item.source} pending={pending} />
        {pendingReset && (
          <span>Reverts to the {fallbackLabel}{isSecret ? '' : `: ${fmt(item.fallback, item.kind)}`}</span>
        )}
        {!pendingReset && isSecret && <span>{item.is_set ? 'Set' : 'Not set'}</span>}
        {!pendingReset && !isSecret && item.default !== null && item.default !== undefined && (
          <span>Default: <span className="font-mono">{fmt(item.default, item.kind)}</span></span>
        )}
        <span className="flex-1" />
        {pending ? (
          <Button variant="flat" onClick={onUndo} className={BTN_SM}>Undo</Button>
        ) : item.source === 'saved' && (
          <Button variant="flat" onClick={onReset} className={BTN_SM}
            tooltip={`Stop overriding and use the ${fallbackLabel}`}>
            <RotateCcwIcon className="h-3 w-3 shrink-0" /> Reset
          </Button>
        )}
      </Flex>
    </RowShell>
  )
}

// What an empty read-only setting means.
const EMPTY_LABELS = {
  DOCKER_HOST: 'Docker default (local socket)',
  LOG_FILE: 'Off - logs go to the console only',
}

/** A setting that can't be changed here: plain text, not a form field. */
function ReadOnlyRow({ item }) {
  const empty = item.value === null || item.value === ''
  const showDefault = item.default !== null && item.default !== undefined
    && String(item.default) !== String(item.value)
  return (
    <Grid cols={1} responsive={false} gap={1} className="px-4 py-2.5 md:grid-cols-[minmax(0,2fr)_minmax(0,3fr)] md:gap-6">
      <SettingInfo item={item} />
      <Stack gap={1} className="min-w-0 md:pt-0.5">
        <BodyText as="div" id={`setting-${item.key}`} className="break-all font-mono !text-[13px] !text-app-strong">
          {empty ? <span className="font-sans text-app-muted">{EMPTY_LABELS[item.key] ?? 'Not set'}</span> : String(item.value)}
        </BodyText>
        <Flex align="center" wrap gap={1} className="gap-x-3 text-xs text-app-muted">
          <SourceTag source={item.source} />
          {showDefault && (
            <span>Default: <span className="break-all font-mono">{fmt(item.default, item.kind)}</span></span>
          )}
        </Flex>
      </Stack>
    </Grid>
  )
}
