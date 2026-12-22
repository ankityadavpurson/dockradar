import { useCallback, useEffect, useState } from 'react'
import Alert from 'xedonium/Alert'
import Button from 'xedonium/Button'
import Card from 'xedonium/Card'
import HelperText from 'xedonium/HelperText'
import Input from 'xedonium/Input'
import Label from 'xedonium/Label'
import PasswordInput from 'xedonium/PasswordInput'
import PencilIcon from 'xedonium/icons/Pencil'
import PlugZapIcon from 'xedonium/icons/PlugZap'
import PlusIcon from 'xedonium/icons/Plus'
import SaveIcon from 'xedonium/icons/Save'
import Trash2Icon from 'xedonium/icons/Trash2'
import Flex from 'xedonium/Flex'
import Grid from 'xedonium/Grid'
import Stack from 'xedonium/Stack'
import { registriesApi, registryHostOf } from '../api/client'
import { BTN, BTN_SM, INPUT } from './compact'
import ConfirmDialog from './ConfirmDialog'
import AppLoader from './AppLoader'
import BodyText from 'xedonium/BodyText'

const HINTS = {
  'ghcr.io': <>Username: your GitHub username. Token: a <strong>classic</strong> personal access token with only the <code>read:packages</code> scope (fine-grained tokens don’t work with GHCR).</>,
  'docker.io': <>Username: your Docker Hub username. Token: a Docker Hub access token with read access.</>,
}
const DEFAULT_HINT = <>Use a read-only token where the registry offers one.</>

const CARD_ID = 'registries-card'

const EMPTY_FORM = { host: '', username: '', password: '', image: '', editing: false, needsToken: false }

/**
 * Settings → Registries: credentials used to check and pull private images.
 * Saved straight away (separately from the settings save bar). Passwords are
 * never sent back by the server.
 */
export default function RegistriesCard({ prefill, notify, onSaved, containers = [] }) {
  const [list, setList] = useState(null)
  const [loadError, setLoadError] = useState(null)
  const [form, setForm] = useState(null)          // null = closed
  const [errors, setErrors] = useState({})
  const [busy, setBusy] = useState(null)          // 'save' | 'test' | host being removed
  const [testResult, setTestResult] = useState(null)
  const [confirmRemove, setConfirmRemove] = useState(null)   // saved entry waiting on "Remove?"

  // Containers whose images come from the registry about to lose its credentials.
  const affected = confirmRemove
    ? containers.filter(c => registryHostOf(c.repository) === confirmRemove.host)
    : []

  const load = useCallback(async () => {
    setLoadError(null)
    try {
      setList((await registriesApi.list()).registries)
    } catch (e) {
      setLoadError(e.message)
    }
  }, [])

  useEffect(() => { load() }, [load])

  // Opened from a scan error: start the form for that registry and image.
  useEffect(() => {
    if (!prefill?.host || list === null) return
    const existing = list.find(r => r.host === prefill.host)
    openForm({
      ...EMPTY_FORM,
      host: prefill.host,
      username: existing?.username ?? '',
      image: prefill.image ?? '',
      editing: !!existing,
      needsToken: !!existing?.locked,
    })
    document.getElementById(CARD_ID)?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  }, [prefill, list === null]) // eslint-disable-line react-hooks/exhaustive-deps

  function openForm(values) {
    setForm(values)
    setErrors({})
    setTestResult(null)
  }

  function setField(key, value) {
    setForm(f => ({ ...f, [key]: value }))
    setErrors(e => { const n = { ...e }; delete n[key]; return n })
    setTestResult(null)
  }

  function handleError(e) {
    if (e.status === 422 && e.detail?.errors) setErrors(e.detail.errors)
    else notify?.(e.message, 'error')
  }

  async function save() {
    setBusy('save')
    try {
      const res = await registriesApi.save(form.host.trim(), form.username.trim(), form.password)
      setList(res.registries)
      notify?.(`Credentials for ${res.host} saved. Rescanning its images…`, 'success')
      setForm(null)
      // Check every image from this registry again with the new credentials
      // (res.host is normalized, e.g. index.docker.io → docker.io).
      onSaved?.(res.host)
    } catch (e) {
      handleError(e)
    } finally {
      setBusy(null)
    }
  }

  async function test() {
    setBusy('test')
    setTestResult(null)
    try {
      setTestResult(await registriesApi.test({
        host: form.host.trim(), username: form.username.trim(),
        password: form.password, image: form.image.trim(),
      }))
    } catch (e) {
      handleError(e)
    } finally {
      setBusy(null)
    }
  }

  async function remove(host) {
    setBusy(host)
    try {
      setList((await registriesApi.remove(host)).registries)
      notify?.(`Credentials for ${host} removed.`, 'success')
      if (form?.host === host) setForm(null)
    } catch (e) {
      handleError(e)
    } finally {
      setBusy(null)
    }
  }

  const hostKey = form?.host.trim().toLowerCase()
  const hint = HINTS[hostKey] ?? DEFAULT_HINT

  return (
    <Stack gap={0} id={CARD_ID} className="scroll-mt-4">
      <Card
        title={<span className='font-bold text-lg'>Registries</span>}
        headingLevel={2}
        padded={false}
        className="overflow-hidden"
        subtitle="Sign in to private registries (ghcr.io, Docker Hub, self-hosted) so private images can be checked and pulled. Saved immediately."
      >
        <Stack gap={0} className="divide-y divide-app-border">
          {loadError && (
            <Stack gap={0} className="px-4 py-3">
              <Alert tone="danger"><span className="break-words">Couldn’t load registries: {loadError}</span></Alert>
            </Stack>
          )}

          {list === null && !loadError && (
            <AppLoader variant="inline" label="Loading saved registries…" className="px-4 py-3" />
          )}

          {list?.length === 0 && !form && (
            <BodyText as="div" className="px-4 py-3 !text-app-muted">
              No credentials saved. Public images don’t need any.
            </BodyText>
          )}

          {list?.map(r => (
            <Flex key={r.host} align="center" wrap gap={3} className="px-4 py-2.5">
              <Stack gap={0} className="min-w-0 flex-1">
                <BodyText as="div" className="break-all font-mono !text-[13px] !text-app-strong">{r.host}</BodyText>
                <HelperText as="div" className="break-all">
                  {r.locked
                    ? <span className="text-red-600 dark:text-red-400">Saved token for {r.username} can’t be decrypted - restore the encryption key and restart, or enter the token again.</span>
                    : <>Signed in as {r.username}</>}
                </HelperText>
              </Stack>
              <Button variant="flat" className={BTN_SM}
                onClick={() => openForm({ ...EMPTY_FORM, host: r.host, username: r.username, editing: true, needsToken: r.locked })}>
                <PencilIcon className="h-3.5 w-3.5 shrink-0" /> Edit
              </Button>
              <Button variant="flat" className={BTN_SM} disabled={busy === r.host}
                onClick={() => setConfirmRemove(r)} aria-label={`Remove credentials for ${r.host}`}>
                <Trash2Icon className="h-3.5 w-3.5 shrink-0" /> {busy === r.host ? 'Removing…' : 'Remove'}
              </Button>
            </Flex>
          ))}

          {form ? (
            <Stack gap={3} className="px-4 py-3">
              <Grid cols={1} responsive={false} gap={3} className="md:grid-cols-2">
                <Field id="reg-host" label="Registry host" error={errors.host}>
                  <Input id="reg-host" value={form.host} onChange={v => setField('host', v)}
                    placeholder="ghcr.io" disabled={form.editing} invalid={!!errors.host}
                    autoComplete="off" spellCheck={false} className={INPUT} />
                </Field>
                <Field id="reg-user" label="Username" error={errors.username}>
                  <Input id="reg-user" value={form.username} onChange={v => setField('username', v)}
                    invalid={!!errors.username} autoComplete="off" spellCheck={false} className={INPUT} />
                </Field>
                <Field id="reg-pass" label="Password or access token" error={errors.password}>
                  <PasswordInput id="reg-pass" value={form.password} onChange={v => setField('password', v)}
                    placeholder={form.editing && !form.needsToken ? '•••••••• saved - type to replace' : ''}
                    autoComplete="new-password" aria-invalid={!!errors.password} className={INPUT} />
                </Field>
                <Field id="reg-image" label="Test with image (optional)">
                  <Input id="reg-image" value={form.image} onChange={v => setField('image', v)}
                    placeholder={`${hostKey || 'ghcr.io'}/owner/app`} autoComplete="off" spellCheck={false} className={INPUT} />
                </Field>
              </Grid>
              <HelperText className="!text-[13px] leading-relaxed">{hint}</HelperText>

              {testResult && (
                <Alert tone={testResult.success ? 'success' : 'danger'}>
                  <span className="break-words">{testResult.message}</span>
                </Alert>
              )}

              <Flex align="center" wrap gap={2}>
                <Button onClick={save} disabled={!!busy || !form.host.trim() || !form.username.trim() || ((!form.editing || form.needsToken) && !form.password)} className={BTN}>
                  <SaveIcon className="h-4 w-4 shrink-0" /> {busy === 'save' ? 'Saving…' : 'Save'}
                </Button>
                <Button variant="secondary" onClick={test} disabled={!!busy || !form.host.trim() || !form.username.trim() || ((!form.editing || form.needsToken) && !form.password)} className={BTN}>
                  <PlugZapIcon className="h-4 w-4 shrink-0" /> {busy === 'test' ? 'Testing…' : 'Test'}
                </Button>
                <Button variant="flat" onClick={() => setForm(null)} disabled={busy === 'save'} className={BTN}>Cancel</Button>
              </Flex>
            </Stack>
          ) : list !== null && (
            <Stack gap={0} align="start" className="px-4 py-2.5">
              <Button variant="secondary" onClick={() => openForm({ ...EMPTY_FORM })} className={BTN}>
                <PlusIcon className="h-4 w-4 shrink-0" /> Add registry
              </Button>
            </Stack>
          )}
        </Stack>
      </Card>

      <ConfirmDialog
        open={!!confirmRemove}
        title={`Remove credentials for ${confirmRemove?.host}?`}
        message={confirmRemove
          ? `The saved username (${confirmRemove.username}) and token for ${confirmRemove.host} will be deleted from DockRadar. This can't be undone - you'd have to enter the token again.`
          : ''}
        confirmLabel="Remove"
        danger
        onConfirm={() => { const host = confirmRemove.host; setConfirmRemove(null); remove(host) }}
        onCancel={() => setConfirmRemove(null)}
      >
        {confirmRemove && (
          <Alert tone="warning" className="mt-3" title="Private images will stop working">
            {affected.length > 0 ? (
              <span className="break-words">
                {affected.length === 1 ? 'This container uses' : `These ${affected.length} containers use`}{' '}
                {confirmRemove.host}: <span className="font-mono">{affected.map(c => c.name).join(', ')}</span>.
                If {affected.length === 1 ? 'its image is' : 'their images are'} private, scans will show an
                error and updates won’t be able to pull until you add credentials again.
              </span>
            ) : (
              <span className="break-words">
                No current container uses {confirmRemove.host}, but any private image from it
                won’t be checked or pulled without these credentials.
              </span>
            )}
          </Alert>
        )}
      </ConfirmDialog>
    </Stack>
  )
}

function Field({ id, label, error, children }) {
  return (
    <Stack gap={1} className="min-w-0">
      <Label htmlFor={id} className="!text-app-text">{label}</Label>
      {children}
      {error && <HelperText role="alert" className="!text-[13px] !text-red-600 dark:!text-red-400">{error}</HelperText>}
    </Stack>
  )
}
