import { useCallback, useEffect, useState } from 'react'
import Alert from 'xedonium/Alert'
import ArrowLeftIcon from 'xedonium/icons/ArrowLeft'
import BodyText from 'xedonium/BodyText'
import Button from 'xedonium/Button'
import Chip from 'xedonium/Chip'
import CheckCircleIcon from 'xedonium/icons/CheckCircle'
import CopyIcon from 'xedonium/icons/Copy'
import DownloadIcon from 'xedonium/icons/Download'
import FileCode2Icon from 'xedonium/icons/FileCode2'
import FileUpload from 'xedonium/FileUpload'
import ListIcon from 'xedonium/icons/List'
import Flex from 'xedonium/Flex'
import Grid from 'xedonium/Grid'
import HelperText from 'xedonium/HelperText'
import AppLoader from './AppLoader'
import PageHeader from 'xedonium/PageHeader'
import Stack from 'xedonium/Stack'
import { buildFileLabels, composeApi } from '../api/client'
import ComposeFileEditor from './ComposeFileEditor'
import ComposeStackDetail from './ComposeStackDetail'
import ConfirmDialog from './ConfirmDialog'
import ComposeLinkDialog from './ComposeLinkDialog'
import ComposeOverview from './ComposeOverview'
import { BTN, ICON } from './compact'

// ── Helper components ─────────────────────────────────────────────────────────

function StatusMsg({ msg, isError, onDismiss }) {
  if (!msg) return null
  return (
    <Alert tone={isError ? 'danger' : 'success'} onClose={onDismiss}>
      <span className="break-words">{msg}</span>
    </Alert>
  )
}

// ── Post-update download panel ────────────────────────────────────────────────

function DownloadPanel({ file, onClose }) {
  const [copied, setCopied] = useState(false)
  const [content, setContent] = useState(null)

  useEffect(() => {
    composeApi.getContent(file.file_id)
      .then(d => setContent(d.content))
      .catch(() => { })
  }, [file.file_id])

  function handleDownload() {
    window.open(`/api/compose/${file.file_id}/download`, '_blank')
  }

  async function handleCopy() {
    if (!content) return
    try {
      await navigator.clipboard.writeText(content)
      setCopied(true)
      setTimeout(() => setCopied(false), 2000)
    } catch {
      // fallback for non-https
      const el = document.createElement('textarea')
      el.value = content
      document.body.appendChild(el)
      el.select()
      document.execCommand('copy')
      document.body.removeChild(el)
      setCopied(true)
      setTimeout(() => setCopied(false), 2000)
    }
  }

  return (
    <Alert tone="success" title="Download" onClose={onClose} icon={<CheckCircleIcon className="h-4 w-4 shrink-0" />}>
      <BodyText className="mb-3 !text-inherit">
        Download or copy the <span className="font-mono font-semibold">{file.filename}</span> compose file.
      </BodyText>
      <Flex gap={2}>
        <Button onClick={handleDownload} className="flex-1">
          <DownloadIcon className="h-[13px] w-[13px] shrink-0" />
          Download .yml
        </Button>
        <Button variant="secondary" onClick={handleCopy} disabled={!content}
          className="flex-1">
          <CopyIcon className="h-[13px] w-[13px] shrink-0" />
          {copied ? 'Copied!' : content === null ? 'Loading file…' : 'Copy to clipboard'}
        </Button>
      </Flex>
    </Alert>
  )
}

// ── Main component ────────────────────────────────────────────────────────────

const OVERVIEW = '__all__'   // the all-containers table

/** A stack in the side list: its name, how many containers use it, its project. */
function StackNavItem({ file, label, selected, onSelect }) {
  return (
    <Button variant={selected ? 'secondary' : 'flat'} onClick={onSelect} aria-current={selected ? 'page' : undefined}
      className="w-full !justify-start !px-3 !py-2 !normal-case !tracking-normal">
      <FileCode2Icon className="h-4 w-4 shrink-0 text-app-soft" />
      <Stack gap={0} className="min-w-0 flex-1 text-left">
        <span className="truncate font-mono text-[13px] text-app-text">{label}</span>
        <span className="truncate text-xs font-normal text-app-muted">
          {file.project ? `project ${file.project}` : 'no project set'}
        </span>
      </Stack>
      <Chip size="sm" tone={file.matched > 0 ? 'success' : file.project ? 'default' : 'warning'} className="shrink-0 tabular-nums">
        {file.matched}
      </Chip>
    </Button>
  )
}

/**
 * Compose stacks page (#/compose): each uploaded compose file runs as a
 * project on a host, and containers of that project are linked automatically.
 * The side list picks a stack; the main pane shows its settings, the files it
 * needs (.env, env_file) with a preflight check, and its services' containers.
 */
export default function ComposePage({ containers, hosts = [], onBack, onChanged, lastUpdatedFile }) {
  const [composeFiles, setComposeFiles] = useState([])
  const [loaded, setLoaded] = useState(false)   // first list fetched (or failed)
  const [uploading, setUploading] = useState(false)
  const [statusMsg, setStatusMsg] = useState(null)
  const [isError, setIsError] = useState(false)
  const [editingFile, setEditingFile] = useState(null)   // ComposeFile being edited
  const [downloadFile, setDownloadFile] = useState(null)   // ComposeFile for download panel
  const [selectedId, setSelectedId] = useState(OVERVIEW)   // a stack's file_id, or OVERVIEW
  const [linkContainer, setLinkContainer] = useState(null) // container in the link dialog
  const [confirmDelete, setConfirmDelete] = useState(null) // stack waiting on a yes

  const notify = useCallback((msg, error = false) => { setStatusMsg(msg); setIsError(error) }, [])

  const refresh = useCallback(async () => {
    try {
      setComposeFiles(await composeApi.list())
      if (onChanged) await onChanged()   // containers carry their compose_source
    } catch (e) { notify(`Failed to load: ${e.message}`, true) }
    finally { setLoaded(true) }
  }, [notify, onChanged])

  useEffect(() => { refresh() }, [refresh])

  // If a compose update just finished, auto-open the download panel for the relevant file
  useEffect(() => {
    if (lastUpdatedFile) setDownloadFile(lastUpdatedFile)
  }, [lastUpdatedFile])

  // A deleted stack goes back to the overview.
  useEffect(() => {
    if (loaded && selectedId !== OVERVIEW && !composeFiles.some(f => f.file_id === selectedId)) setSelectedId(OVERVIEW)
  }, [loaded, composeFiles, selectedId])

  async function handleFiles(files) {
    const yamlFiles = [...files].filter(f => f.name.endsWith('.yml') || f.name.endsWith('.yaml'))
    if (!yamlFiles.length) { notify('Only .yml / .yaml files accepted.', true); return }
    setUploading(true)
    const saved = []
    for (const f of yamlFiles) {
      try { saved.push((await composeApi.upload(f)).compose_file) }
      catch (e) { notify(`Failed to upload ${f.name}: ${e.message}`, true) }
    }
    setUploading(false)
    if (saved.length > 0) {
      const auto = saved.filter(f => f.project)
      notify(`Uploaded ${saved.length} file${saved.length > 1 ? 's' : ''}.` + (auto.length
        ? ` Linked to running project${auto.length > 1 ? 's' : ''} ${auto.map(f => f.project).join(', ')}.`
        : ' Set its compose project to link containers automatically.'))
      setSelectedId(saved[saved.length - 1].file_id)
    }
    await refresh()
  }

  async function handleDeleteFile(f) {
    try { await composeApi.deleteFile(f.file_id); notify(`Deleted ${f.label}.`); await refresh() }
    catch (e) { notify(`Delete failed: ${e.message}`, true) }
  }

  function handleEditorSave(res) {
    setEditingFile(null)
    const broken = res?.broken_links || []
    notify(broken.length
      ? `Compose file saved. ${broken.length} link${broken.length > 1 ? 's' : ''} now point at a removed service: ${broken.map(b => b.container_name).join(', ')}.`
      : 'Compose file saved.', broken.length > 0)
    refresh()
  }

  const labels = buildFileLabels(composeFiles)
  const linkedCount = containers.filter(c => c.compose_source?.mode === 'stored' && c.compose_source?.status === 'ok').length
  const selected = composeFiles.find(f => f.file_id === selectedId)

  let main
  if (!loaded) {
    main = <AppLoader variant="inline" label="Loading compose stacks…" className="py-6" />
  } else if (editingFile) {
    main = <ComposeFileEditor file={editingFile} onSave={handleEditorSave} onCancel={() => setEditingFile(null)} />
  } else if (selected) {
    main = (
      <ComposeStackDetail key={selected.file_id} file={selected} hosts={hosts} containers={containers} labels={labels}
        onChanged={refresh} onNotify={notify}
        onEdit={setEditingFile} onDownload={setDownloadFile} onDelete={setConfirmDelete} />
    )
  } else {
    main = <ComposeOverview containers={containers} onOpenStack={setSelectedId} onLink={setLinkContainer} />
  }

  return (<>
    {/* PageHeader brings its own bottom margin, so it sits outside the Stack's gap. */}
    <PageHeader title="Compose stacks"
      subtitle={`Each compose file runs as a project on a host. ${linkedCount} container${linkedCount !== 1 ? 's' : ''} use${linkedCount === 1 ? 's' : ''} a stack.`}>
      <Button variant="flat" onClick={onBack} className={BTN}>
        <ArrowLeftIcon className={ICON} />
        Dashboard
      </Button>
    </PageHeader>

    <Stack gap={3} className="pb-6">
      <StatusMsg msg={statusMsg} isError={isError} onDismiss={() => setStatusMsg(null)} />
      {downloadFile && <DownloadPanel file={downloadFile} onClose={() => setDownloadFile(null)} />}

      <Grid cols={1} gap={4} className="items-start lg:!grid-cols-[300px_minmax(0,1fr)]">
        {/* Side list: upload, stacks, containers without a compose file */}
        <Stack gap={3} className="min-w-0 lg:sticky lg:top-4">
          <FileUpload
            label={uploading ? 'Uploading…' : 'Drop compose files here, or browse (.yml / .yaml)'}
            accept=".yml,.yaml"
            multiple
            clearOnSelect
            disabled={uploading}
            onChange={handleFiles}
          />
          <Stack gap={1}>
            <Button variant={selectedId === OVERVIEW && !editingFile ? 'secondary' : 'flat'}
              onClick={() => { setEditingFile(null); setSelectedId(OVERVIEW) }}
              aria-current={selectedId === OVERVIEW ? 'page' : undefined}
              className="w-full !justify-start !px-3 !py-2 !normal-case !tracking-normal">
              <ListIcon className="h-4 w-4 shrink-0 text-app-soft" />
              <Stack gap={0} className="min-w-0 flex-1 text-left">
                <span className="truncate text-[13px] font-semibold text-app-text">All containers</span>
                <span className="truncate text-xs font-normal text-app-muted">their compose files</span>
              </Stack>
              <Chip size="sm" className="shrink-0 tabular-nums">{containers.length}</Chip>
            </Button>
          {composeFiles.length > 0 && (
            <Stack gap={1}>
              {composeFiles.map(f => (
                <StackNavItem key={f.file_id} file={f} label={labels[f.file_id]}
                  selected={!editingFile && f.file_id === selectedId}
                  onSelect={() => { setEditingFile(null); setSelectedId(f.file_id) }} />
              ))}
            </Stack>
          )}
          </Stack>
          <HelperText>
            A container whose own compose file DockRadar can read keeps using that file, unless you link it to a stack.
          </HelperText>
        </Stack>

        <Stack gap={3} className="min-w-0">{main}</Stack>
      </Grid>
    </Stack>

    {linkContainer && (
      <ComposeLinkDialog
        container={linkContainer}
        onClose={() => setLinkContainer(null)}
        onLinked={async () => { await refresh(); setLinkContainer(null) }}
      />
    )}

    <ConfirmDialog
      open={!!confirmDelete}
      title={`Delete ${confirmDelete?.label}?`}
      message={[
        'The compose file, its uploaded files (.env, env_file) and its links are deleted. This can\'t be undone.',
        confirmDelete?.matched > 0 &&
          `${confirmDelete.matched} container${confirmDelete.matched > 1 ? 's' : ''} use${confirmDelete.matched === 1 ? 's' : ''} it and will have no compose file unless DockRadar can read their own.`,
        'Running containers are not touched.',
      ].filter(Boolean).join('\n')}
      confirmLabel="Delete"
      danger
      onConfirm={() => { const f = confirmDelete; setConfirmDelete(null); handleDeleteFile(f) }}
      onCancel={() => setConfirmDelete(null)}
    />
  </>)
}
