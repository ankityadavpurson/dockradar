import { useEffect, useState } from 'react'
import AppLoader from './AppLoader'
import Alert from 'xedonium/Alert'
import Button from 'xedonium/Button'
import Card from 'xedonium/Card'
import FileCode2Icon from 'xedonium/icons/FileCode2'
import SaveIcon from 'xedonium/icons/Save'
import TextArea from 'xedonium/TextArea'
import XCircleIcon from 'xedonium/icons/XCircle'
import Flex from 'xedonium/Flex'
import { composeApi } from '../api/client'
import { EDITOR_CARD } from './compact'

/**
 * Inline YAML editor for a stored compose file. Fetches the raw content on
 * mount, saves via `composeApi.updateContent`, and calls `onSave()` on success.
 * Shared by the Compose stacks page and the details-drawer edit action.
 */
export default function ComposeFileEditor({ file, onSave, onCancel }) {
  const [content, setContent] = useState('')
  const [loaded, setLoaded] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState(null)

  useEffect(() => {
    composeApi.getContent(file.file_id)
      .then(d => setContent(d.content))
      .catch(e => setError(e.message))
      .finally(() => setLoaded(true))
  }, [file.file_id])

  async function handleSave() {
    setSaving(true)
    setError(null)
    try {
      onSave(await composeApi.updateContent(file.file_id, content))
    } catch (e) {
      setError(e.message)
    } finally {
      setSaving(false)
    }
  }

  return (
    <Card
      padded={false}
      className={`overflow-hidden ${EDITOR_CARD}`}
      title={
        <Flex as="span" align="center" gap={2} className="normal-case tracking-normal">
          <FileCode2Icon className="h-4 w-4 shrink-0 text-app-muted" />
          <span className="font-mono text-[13px] font-normal">{file.filename}</span>
        </Flex>
      }
      actions={<>
        <Button onClick={handleSave} disabled={saving}>
          <SaveIcon className="h-3 w-3 shrink-0" />{saving ? 'Saving…' : 'Save'}
        </Button>
        {onCancel && (
          <Button variant="flat" onClick={onCancel} aria-label="Cancel edit" tooltip="Cancel edit">
            <XCircleIcon className="h-4 w-4 shrink-0" />
          </Button>
        )}
      </>}
    >

      {error && <Alert tone="danger" className="m-3"><span className="break-words">{error}</span></Alert>}

      {!loaded && (
        <AppLoader variant="inline" label={`Loading ${file.filename}…`} className="justify-center py-8" />
      )}

      {loaded && <TextArea
        value={content}
        onChange={setContent}
        spellCheck={false}
        rows={16}
        resize={false}
        aria-label={`Contents of ${file.filename}`}
        className="!border-0 !px-4 !py-3 font-mono !text-[13px] leading-relaxed"
      />}
    </Card>
  )
}
