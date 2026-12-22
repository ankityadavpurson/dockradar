import { useEffect, useState } from 'react'
import Alert from 'xedonium/Alert'
import Button from 'xedonium/Button'
import Card from 'xedonium/Card'
import CodeDisplay from 'xedonium/CodeDisplay'
import AppLoader from './AppLoader'
import TextArea from 'xedonium/TextArea'
import Flex from 'xedonium/Flex'
import Stack from 'xedonium/Stack'
import { composeApi } from '../api/client'
import DiffView from './DiffView'
import Modal from './Modal'
import { EDITOR_CARD } from './compact'
import HelperText from 'xedonium/HelperText'

// Fetches the compose diff from the server, shows the current vs proposed image,
// highlights changed lines in the compose file, then saves + runs on confirm.
const ComposeUpdateDialog = ({ container, onConfirm, onCancel }) => {
  const [diff, setDiff] = useState(null)   // response from /compose-diff
  const [content, setContent] = useState('')     // editable proposed content
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState(null)
  const [showFull, setShowFull] = useState(false) // toggle between diff and full editor

  useEffect(() => {
    setLoading(true)
    composeApi.diff(container)
      .then(d => { setDiff(d); setContent(d.proposed_content); setLoading(false) })
      .catch(e => { setError(e.message); setLoading(false) })
  }, [container.name, container.host_id]) // eslint-disable-line react-hooks/exhaustive-deps

  async function handleUpdate() {
    setSaving(true)
    setError(null)
    try {
      // Only stored (uploaded) files are editable/savable, and only when the
      // content actually changed - otherwise skip the write. In label mode the
      // backend runs compose against the real file (and rewrites the tag itself).
      if (diff.editable && diff.file_id && content !== diff.current_content) {
        await composeApi.updateContent(diff.file_id, content)
      }
      onConfirm(container)
    } catch (e) {
      setError(e.message)
      setSaving(false)
    }
  }

  // Label mode needs to rewrite the real file to move a pinned tag; if DockRadar
  // can't write it (permissions / read-only mount), block that upgrade.
  const cannotWrite = !!diff && diff.editable === false && diff.has_change
    && container.compose?.writable === false
  // Stored stacks: the agent's preflight (missing .env / env_file, relative
  // mounts without a project folder). It runs again before the update.
  const check = diff?.check
  const blocked = !!check && !check.ok

  const title = (
    <span className="block min-w-0 normal-case tracking-normal">
      <span className="block truncate">Compose update - {container.name}</span>
      {diff && (
        <span className="block truncate font-mono text-xs font-normal text-app-muted">
          {diff.filename} · service: {diff.service_name}
          {diff.mode === 'labels' && ' · via its own compose project'}
          {diff.mode === 'stored' && (diff.via === 'auto' ? ' · stack matched automatically' : ' · linked stack')}
        </span>
      )}
    </span>
  )

  const footer = (
    <>
      <span className={`flex-1 text-[13px] ${cannotWrite || blocked ? 'text-red-500' : 'text-app-muted'}`}>
        {cannotWrite
          ? 'DockRadar can’t write this compose file - grant its user write access, or mount it read-write.'
          : blocked
            ? 'Fix the stack first (Compose stacks → Files it needs).'
          : diff?.has_change
            ? (diff.editable === false
                ? 'The tag in the container’s own compose file will be updated (backup kept), then pull + up -d.'
                : 'File will be saved, then compose pull + up -d will run.')
            : 'compose pull + up -d will run without file changes.'}
      </span>
      <Button onClick={handleUpdate} disabled={loading || saving || !!error || cannotWrite || blocked}>
        {saving ? 'Updating…' : 'Confirm & Update'}
      </Button>
      <Button variant="secondary" onClick={onCancel}>Cancel</Button>
    </>
  )

  return (
    <Modal title={title} onClose={onCancel} size="lg" footer={footer} ariaLabel={`Compose update ${container.name}`}>
      {loading && <AppLoader variant="inline" label="Preparing the compose file changes…" className="justify-center py-6" />}

      {error && <Alert tone="danger"><span className="break-words">{error}</span></Alert>}

      {diff && !loading && (<>
        {check && check.errors.length > 0 && (
          <Alert tone="danger" title="This stack can't run on the host yet">
            <Stack gap={1}>{check.errors.map((e, i) => <span key={i} className="break-words">{e}</span>)}</Stack>
          </Alert>
        )}
        {check && check.warnings.length > 0 && (
          <Alert tone="warning">
            <Stack gap={1}>{check.warnings.map((w, i) => <span key={i} className="break-words">{w}</span>)}</Stack>
          </Alert>
        )}
        {/* Image change summary */}
        <Card title="Image change" padded={false} className="overflow-hidden">
          <Stack gap={2} className="p-3">
            <Flex align="baseline" gap={2}>
              <span className="w-14 shrink-0 text-xs text-app-muted">Current</span>
              <code className="break-all bg-red-500/10 px-2 py-0.5 text-[13px] text-red-700 dark:text-red-300">{diff.current_image}</code>
            </Flex>
            <Flex align="baseline" gap={2}>
              <span className="w-14 shrink-0 text-xs text-app-muted">Latest</span>
              <code className="break-all bg-emerald-500/10 px-2 py-0.5 text-[13px] text-emerald-800 dark:text-emerald-300">{diff.latest_image}</code>
            </Flex>
            {!diff.has_change && (
              <HelperText as="div" className="mt-1 !text-[13px]">
                ✓ Image tag is already up to date - <code>pull + up -d</code> will refresh the image without file changes.
              </HelperText>
            )}
            {diff.has_change && diff.editable === false && (
              <HelperText as="div" className="mt-1 !text-[13px]">
                DockRadar will update the <code>image:</code> tag to <code>{diff.latest_image}</code> in
                the container’s own compose file (<code>{diff.filename}</code>), keeping a{' '}
                <code>.bak</code> backup, then run <code>pull + up -d</code>.
              </HelperText>
            )}
          </Stack>
        </Card>

        {/* Compose file diff / editor (editable = uploaded copy) or read-only view (label mode) */}
        <Card
          padded={false}
          className={`overflow-hidden ${EDITOR_CARD}`}
          title={diff.editable === false
            ? (diff.has_change ? 'File change (applied on confirm)' : 'Compose file (read-only)')
            : showFull ? 'Compose file (editable)' : 'File changes'}
          actions={diff.editable !== false && (
            <Button variant="flat" onClick={() => setShowFull(s => !s)}>
              {showFull ? 'Show diff' : 'Edit full file'}
            </Button>
          )}
        >

          {diff.editable === false ? (
            diff.has_change ? (
              <DiffView current={diff.current_content} proposed={diff.proposed_content} />
            ) : (
              <CodeDisplay code={diff.current_content} language="yaml" maxHeight={260} className="!border-0" />
            )
          ) : showFull ? (
            <TextArea
              value={content}
              onChange={setContent}
              spellCheck={false}
              rows={12}
              aria-label="Compose file contents"
              className="!border-0 font-mono !text-[13px] leading-relaxed"
            />
          ) : (
            diff.has_change
              ? <DiffView current={diff.current_content} proposed={content} />
              : <HelperText as="div" className="px-3 py-4 !text-[13px]">No changes to the compose file.</HelperText>
          )}
        </Card>
      </>)}
    </Modal>
  )
}

export default ComposeUpdateDialog
