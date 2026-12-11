import { useEffect, useState } from 'react'
import Alert from 'xedonium/Alert'
import Button from 'xedonium/Button'
import FileUpload from 'xedonium/FileUpload'
import HelperText from 'xedonium/HelperText'
import LinkIcon from 'xedonium/icons/Link'
import Stack from 'xedonium/Stack'
import { buildFileLabels, composeApi } from '../api/client'
import Modal from './Modal'
import ServicePicker from './ServicePicker'
import BodyText from 'xedonium/BodyText'

/** The service of a compose file most likely to define container c. */
function guessService(file, c) {
  if (c.compose?.service && file.services.includes(c.compose.service)) return c.compose.service
  if (file.services.length === 1) return file.services[0]
  return ''
}

/**
 * Focused per-container linker: pick a stored compose file + service and link
 * this container to it. When its file isn't stored yet, it can be uploaded
 * here: it becomes a stack, and when DockRadar recognises the container's own
 * project in it the container is linked automatically.
 */
export default function ComposeLinkDialog({ container, onLinked, onClose, onOpenManager }) {
  const [composeFiles, setComposeFiles] = useState([])
  const [loading, setLoading] = useState(true)
  const [fileId, setFileId] = useState('')
  const [service, setService] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState(null)
  const [uploading, setUploading] = useState(false)
  const [uploaded, setUploaded] = useState(null)   // message after an upload

  useEffect(() => {
    // Start from the best guess: a stack it matches, or the one it's linked to.
    const src = container.compose_source
    const guess = src?.candidates?.[0] ||
      (src?.file_id && { file_id: src.file_id, service: src.service || container.compose?.service || '' })
    composeApi.list()
      .then(files => {
        setComposeFiles(files)
        if (guess && files.some(f => f.file_id === guess.file_id)) {
          setFileId(guess.file_id)
          setService(files.find(f => f.file_id === guess.file_id).services.includes(guess.service) ? guess.service : '')
        }
      })
      .catch(e => setError(e.message))
      .finally(() => setLoading(false))
  }, [container.compose_source])

  const labels = buildFileLabels(composeFiles)
  const canLink = fileId && service && !saving

  async function handleUpload(files) {
    const f = [...files].find(x => x.name.endsWith('.yml') || x.name.endsWith('.yaml'))
    if (!f) { setError('Only .yml / .yaml files are accepted.'); return }
    setUploading(true)
    setError(null)
    try {
      const stack = (await composeApi.upload(f)).compose_file
      // Its own project, recognised on upload: the stack already covers it
      // (unless DockRadar reads its own file, which then still wins).
      const auto = stack.project && stack.project === container.compose?.project &&
        (!stack.host_id || stack.host_id === container.host_id) && stack.services.includes(container.compose?.service) &&
        container.compose_source?.mode !== 'labels'
      if (auto) { onLinked(); return }
      setComposeFiles(await composeApi.list())
      setFileId(stack.file_id)
      setService(guessService(stack, container))
      setUploaded(`Uploaded ${stack.filename}` + (stack.project
        ? ` (project ${stack.project}). `
        : '. ') + 'Check the service, then link.')
    } catch (e) {
      setError(`Failed to upload ${f.name}: ${e.message}`)
    } finally {
      setUploading(false)
    }
  }

  async function handleLink() {
    setSaving(true)
    setError(null)
    try {
      await composeApi.associate(container, fileId, service)
      onLinked()
    } catch (e) {
      setError(e.message)
      setSaving(false)
    }
  }

  const title = (
    <span className="block min-w-0 normal-case tracking-normal">
      <span className="block truncate">Link compose file - {container.name}</span>
      <span className="block truncate text-xs font-normal text-app-muted">
        Use <code>docker compose</code> to update this container.
      </span>
    </span>
  )

  const footer = (
    <>
      <span className="flex-1 text-[13px] text-app-muted">
        {composeFiles.length === 0
          ? 'Upload the compose file that runs this container.'
          : 'Select the file and service that defines this container.'}
      </span>
      <Button onClick={handleLink} disabled={!canLink}>
        <LinkIcon className="h-[13px] w-[13px] shrink-0" />{saving ? 'Linking…' : 'Link'}
      </Button>
      <Button variant="secondary" onClick={onClose}>Cancel</Button>
    </>
  )

  return (
    <Modal title={title} onClose={onClose} size="md" footer={footer} ariaLabel={`Link compose file for ${container.name}`}>
      {error && <Alert tone="danger"><span className="break-words">{error}</span></Alert>}

      {uploaded && <Alert tone="success" onClose={() => setUploaded(null)}><span className="break-words">{uploaded}</span></Alert>}

      {loading ? (
        <BodyText as="div" className="py-6 text-center !text-app-muted">Loading compose files…</BodyText>
      ) : (
        <Stack gap={4}>
          {composeFiles.length > 0 && (
            <ServicePicker
              composeFiles={composeFiles}
              labels={labels}
              selectedFileId={fileId}
              selectedService={service}
              onChange={(fid, svc) => { setFileId(fid); setService(svc) }}
            />
          )}
          <Stack gap={2}>
            <HelperText>
              {composeFiles.length === 0
                ? 'No compose files are stored yet. Upload the one that runs this container:'
                : 'Not in the list? Upload its compose file:'}
            </HelperText>
            <FileUpload
              label={uploading ? 'Uploading…' : 'Drop a compose file here, or browse (.yml / .yaml)'}
              accept=".yml,.yaml"
              clearOnSelect
              disabled={uploading}
              onChange={handleUpload}
            />
            {onOpenManager && (
              <HelperText>
                It needs a .env or a project folder?{' '}
                <Button variant="flat" onClick={onOpenManager} className="!inline-flex !h-auto !p-0 !normal-case !tracking-normal underline">
                  Open Compose stacks
                </Button>
              </HelperText>
            )}
          </Stack>
        </Stack>
      )}
    </Modal>
  )
}
