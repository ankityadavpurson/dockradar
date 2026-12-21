import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import Alert from 'xedonium/Alert'
import Button from 'xedonium/Button'
import Card from 'xedonium/Card'
import KeyIcon from 'xedonium/icons/Key'
import Container from 'xedonium/Container'
import Flex from 'xedonium/Flex'
import Stack from 'xedonium/Stack'
import radarLoader from '../assets/radar-loader.svg'
import { AUTH_REQUIRED_EVENT, CONNECTION_PROBLEMS, composeServiceOf, composeUsable, containerKey } from './api/client'
import ConfirmDialog from './components/ConfirmDialog'
import AutoUpdateDialog from './components/AutoUpdateDialog'
import ContainerTable from './components/ContainerTable'
import Header from './components/Header'
import HostTabs from './components/HostTabs'
import InfoBar from './components/InfoBar'
import Modal from './components/Modal'
import ProgressLog from './components/ProgressLog'
import RemoveContainerDialog from './components/RemoveContainerDialog'
import StatusLegend from './components/StatusLegend'
import Toast from './components/Toast'
import Toolbar from './components/Toolbar'
import { useContainers } from './hooks/useContainers'
import Loader from 'xedonium/Loader'
import HelperText from 'xedonium/HelperText'

// Screens and dialogs that aren't on the first paint load as separate chunks,
// so the container list shows sooner. They're fetched in the background once
// the app is up, so opening one later doesn't wait on the network.
// Shown while a dialog's code is still downloading. It is normally prefetched
// when the browser is idle, but on a slow link the click can come first.
function Opening({ what }) {
  return (
    <Stack gap={0} className="pointer-events-none fixed inset-x-0 bottom-6 z-[70] items-center">
      <Loader variant="inline" label={`Opening ${what}…`}
        className="border border-app-border bg-app-card px-4 py-2 shadow-lg" />
    </Stack>
  )
}

const lazyChunks = {
  ApiKeyPrompt:          () => import('./components/ApiKeyPrompt'),
  ComposeFileEditor:     () => import('./components/ComposeFileEditor'),
  ComposeLinkDialog:     () => import('./components/ComposeLinkDialog'),
  ComposePage:           () => import('./components/ComposePage'),
  ComposeUpdateDialog:   () => import('./components/ComposeUpdateDialog'),
  ContainerDetailDrawer: () => import('./components/ContainerDetailDrawer'),
  ContainerLogsDrawer:   () => import('./components/ContainerLogsDrawer'),
  ErrorDetailDialog:     () => import('./components/ErrorDetailDialog'),
  SettingsPage:          () => import('./components/SettingsPage'),
}
const ApiKeyPrompt          = lazy(lazyChunks.ApiKeyPrompt)
const ComposeFileEditor     = lazy(lazyChunks.ComposeFileEditor)
const ComposeLinkDialog     = lazy(lazyChunks.ComposeLinkDialog)
const ComposePage           = lazy(lazyChunks.ComposePage)
const ComposeUpdateDialog   = lazy(lazyChunks.ComposeUpdateDialog)
const ContainerDetailDrawer = lazy(lazyChunks.ContainerDetailDrawer)
const ContainerLogsDrawer   = lazy(lazyChunks.ContainerLogsDrawer)
const ErrorDetailDialog     = lazy(lazyChunks.ErrorDetailDialog)
const SettingsPage          = lazy(lazyChunks.SettingsPage)

/** Starts downloading every lazy chunk (import() caches them for lazy()). */
function prefetchLazyChunks() {
  for (const load of Object.values(lazyChunks)) load().catch(() => { /* retried when opened */ })
}

const SETTINGS_HASH = '#/settings'
const COMPOSE_HASH = '#/compose'
const pageFromHash = () => ({ [SETTINGS_HASH]: 'settings', [COMPOSE_HASH]: 'compose' })[window.location.hash] || 'home'

const App = () => {
  const {
    containers, scanStatus, health, connectionProblem, retryConnection,
    selected, loading, initialLoading, isBusy, error, toasts, dismissToast, updatingKeys,
    scanningKeys, scanOne, scanRegistry, setAutoUpdate, hosts,
    triggerScan, updateOne, updateSelected, updateAll, deleteContainer, testEmail,
    toggleSelect, selectAll, clearSelection,
    composeUpdateOne,
    logVisible, dismissLog, fetchHealth, fetchContainers, notify,
  } = useContainers()

  // Fetch the lazy screens and dialogs once the first view is on screen.
  useEffect(() => {
    if (initialLoading) return
    const idle = window.requestIdleCallback ?? (cb => setTimeout(cb, 1))
    const cancel = window.cancelIdleCallback ?? clearTimeout
    const id = idle(prefetchLazyChunks)
    return () => cancel(id)
  }, [initialLoading])

  // ── Page (hash routes: #/settings, #/compose) ─────────────────────────────────────────
  const [page, setPage] = useState(pageFromHash)
  const settingsDirtyRef = useRef(false)
  const [pendingNav, setPendingNav] = useState(null)   // hash waiting on "discard changes?"

  useEffect(() => {
    const onHashChange = () => {
      const next = pageFromHash()
      if (page === 'settings' && next !== 'settings' && settingsDirtyRef.current) {
        // Stay on Settings and ask first; replaceState doesn't fire hashchange.
        setPendingNav(window.location.hash || '#/')
        window.history.replaceState(null, '', SETTINGS_HASH)
        return
      }
      setPage(next)
    }
    window.addEventListener('hashchange', onHashChange)
    return () => window.removeEventListener('hashchange', onHashChange)
  }, [page])

  useEffect(() => { window.scrollTo(0, 0) }, [page])

  // ── API key prompt - opened by the first 401 from the API ─────────────────
  const [authNeeded, setAuthNeeded] = useState(null)     // null | { hadKey }
  const [showKeyPrompt, setShowKeyPrompt] = useState(false)
  const keyPromptDismissedRef = useRef(false)

  useEffect(() => {
    const onAuthRequired = (e) => {
      setAuthNeeded(prev => prev ?? { hadKey: !!e.detail?.hadKey })
      // After "Not now", later 401s don't reopen it; the banner offers it again.
      if (!keyPromptDismissedRef.current) setShowKeyPrompt(true)
    }
    window.addEventListener(AUTH_REQUIRED_EVENT, onAuthRequired)
    return () => window.removeEventListener(AUTH_REQUIRED_EVENT, onAuthRequired)
  }, [])

  const openSettings = useCallback(() => { window.location.hash = SETTINGS_HASH }, [])
  const openCompose = useCallback(() => { window.location.hash = COMPOSE_HASH }, [])
  // Set by "Add credentials" on a scan error; opens Settings → Registries with it filled in.
  const [registryPrefill, setRegistryPrefill] = useState(null)   // { host, image } | null
  useEffect(() => { if (page !== 'settings') setRegistryPrefill(null) }, [page])
  const openHome = useCallback(() => { window.location.hash = '#/' }, [])
  const setSettingsDirty = useCallback((dirty) => { settingsDirtyRef.current = dirty }, [])
  const onSettingsSaved = useCallback((changed) => {
    fetchHealth()
    if (changed.includes('HIDDEN_REPOSITORY')) fetchContainers()
  }, [fetchHealth, fetchContainers])

  const [search, setSearch] = useState('')
  const [filterOutdated, setFilterOutdated] = useState(false)
  const [hostFilter, setHostFilter] = useState('')          // host id | '' (all)
  const [logsTarget, setLogsTarget] = useState(null)        // container for live log drawer
  const multiHost = hosts.length > 1
  const [confirmUpdate, setConfirmUpdate] = useState(null)  // ContainerInfo | null
  const [confirmDelete, setConfirmDelete] = useState(null)  // ContainerInfo | null
  const [confirmAuto, setConfirmAuto]     = useState(null)  // ContainerInfo | null - auto-update on/off
  const [confirmAll, setConfirmAll] = useState(false)
  const [confirmSel, setConfirmSel] = useState(false)
  const [confirmCompose, setConfirmCompose] = useState(null) // ContainerInfo | null
  const [detail, setDetail] = useState(null)                 // { name, host_id, host_name } | null
  const [linkContainer, setLinkContainer] = useState(null)   // ContainerInfo | null
  const [autoAfterLink, setAutoAfterLink] = useState(null)   // containerKey: reopen auto-update once linking ends
  const [editFile, setEditFile] = useState(null)             // { file_id, filename } | null
  const [errorDetail, setErrorDetail] = useState(null)       // ContainerInfo | null

  // ── Filtered containers ───────────────────────────────────────────────────
  // Search and "outdated only" first: the host tabs count what they match.
  const matching = useMemo(() => {
    let list = containers
    if (search.trim()) {
      const q = search.toLowerCase()
      list = list.filter(c =>
        c.name.toLowerCase().includes(q) ||
        c.image_name?.toLowerCase().includes(q) ||
        c.repository?.toLowerCase().includes(q)
      )
    }
    if (filterOutdated) {
      list = list.filter(c => c.update_status === 'update_available')
    }
    return list
  }, [containers, search, filterOutdated])

  const visible = useMemo(
    () => (hostFilter ? matching.filter(c => c.host_id === hostFilter) : matching),
    [matching, hostFilter])

  // Containers per host for the host tabs.
  const hostCounts = useMemo(() => {
    const counts = {}
    for (const c of matching) counts[c.host_id] = (counts[c.host_id] ?? 0) + 1
    return counts
  }, [matching])

  // A host removed in Settings drops out of the filter.
  useEffect(() => {
    if (hostFilter && !hosts.some(h => h.id === hostFilter)) setHostFilter('')
  }, [hosts, hostFilter])

  // Container backing the details drawer (its compose_source drives the actions).
  const detailKey       = detail ? containerKey(detail) : null
  const detailContainer = detail ? containers.find(c => containerKey(c) === detailKey) : null
  // After a compose link changes: containers carry their compose_source.
  const refreshCompose  = useCallback(() => fetchContainers(), [fetchContainers])

  // "Link a compose file" from the auto-update dialog: once the link dialog
  // closes (linked or not), reopen auto-update with the refreshed container.
  useEffect(() => {
    if (!autoAfterLink || linkContainer) return
    const c = containers.find(x => containerKey(x) === autoAfterLink)
    setAutoAfterLink(null)
    if (c) setConfirmAuto(c)
  }, [autoAfterLink, linkContainer, containers])
  const openDetail      = c => setDetail({ name: c.name, host_id: c.host_id, host_name: c.host_name })

  // Hosts whose agent isn't connected (their containers show the last known state).
  const offlineHosts = hosts.filter(h => !h.online)

  const outdatedCount = containers.filter(c => c.update_status === 'update_available').length
  // "Update Selected" recreates every selected container (even up-to-date
  // ones), so the badge and dialog must count the full selection.
  const selectedCount = selected.size

  // First-run hint: containers discovered but the server has never scanned.
  const lastScan = scanStatus?.last_scan ?? health?.last_scan
  const showFirstRunHint = !!health && !lastScan && containers.length > 0 && !isBusy

  // Full-page loader until the first health + containers fetch resolves, so the
  // UI is never blank (or a misleading "no containers found") on load.
  if (initialLoading) {
    return (
      <Stack align="center" justify="center" gap={4} className="min-h-screen text-sm text-app-muted">
        <Loader variant="stacked" icon={radarLoader} iconMotion="none" label="Connecting to DockRadar…"
          className="[&_img]:!h-28 [&_img]:!w-28" />
      </Stack>
    )
  }

  return (
    // On Settings the save bar is fixed to the window's bottom: pad the page by its height.
    <Stack gap={0} className={`min-h-screen ${page === 'settings' ? 'pb-14' : ''}`}>

      {connectionProblem && (
        <Alert tone="warning" title="Disconnected.">
          <Flex align="center" wrap gap={3}>
            <span>{CONNECTION_PROBLEMS[connectionProblem]}</span>
            {connectionProblem === 'session'
              ? <Button variant="secondary" onClick={() => window.location.reload()}>Reload</Button>
              : <Button variant="secondary" onClick={retryConnection}>Try again</Button>}
          </Flex>
        </Alert>
      )}
      {health && !health.docker_connected && (health.hosts_total ?? 1) === 1 && (
        <Alert tone="danger" title="Docker unavailable.">
          {hosts.length === 1 && !hosts[0].is_local
            ? <>The agent on {hosts[0].name} isn't connected, or can't reach its Docker daemon. DockRadar can't scan or update its containers until it reconnects.</>
            : <>Can't reach the Docker daemon. DockRadar can't scan or update containers until it reconnects - check that Docker is running and the socket (or DOCKER_HOST) is accessible.</>}
        </Alert>
      )}
      {health && health.hosts_total === 0 && (
        <Alert tone="info" title="No Docker hosts yet.">
          Add a host in Settings → Hosts and run the agent there to start monitoring its containers.
        </Alert>
      )}
      {multiHost && health && !health.docker_connected && offlineHosts.length === hosts.length && (
        <Alert tone="danger" title="No Docker host is reachable.">
          None of the agents are connected. DockRadar can't scan or update containers until one reconnects.
        </Alert>
      )}

      {/* Header */}
      <Header
        health={health}
        disconnected={!!connectionProblem}
        containers={containers}
        page={page}
        onOpenSettings={openSettings}
        onOpenHome={openHome}
      />

      {page === 'settings' ? (
        <Container as="main" maxWidth="max-w-[1400px]" className="pt-4 md:pt-6">
          <Suspense fallback={
            <Stack align="center" justify="center" className="py-16">
              <Loader variant="inline" label="Loading settings…" />
            </Stack>
          }>
            <SettingsPage
              onBack={openHome}
              onSaved={onSettingsSaved}
              onTestEmail={testEmail}
              notify={notify}
              onDirtyChange={setSettingsDirty}
              registryPrefill={registryPrefill}
              onCredentialsSaved={scanRegistry}
              onHostsChanged={() => { fetchHealth(); fetchContainers() }}
              containers={containers}
            />
          </Suspense>
        </Container>
      ) : page === 'compose' ? (
        <Container as="main" maxWidth="max-w-[1400px]" className="pt-4 md:pt-6">
          <Suspense fallback={
            <Stack align="center" justify="center" className="py-16">
              <Loader variant="inline" label="Loading compose stacks…" />
            </Stack>
          }>
            <ComposePage
              containers={containers}
              hosts={hosts}
              onBack={openHome}
              onChanged={refreshCompose}
            />
          </Suspense>
        </Container>
      ) : (
      <Container as="main" maxWidth="max-w-[1400px]" className="pt-2 pb-4 md:pt-3 md:pb-6">

        {/* API key missing or rejected */}
        {authNeeded && !showKeyPrompt && (
          <Alert tone="warning" className="mb-4" title="API key required.">
            <Flex align="center" wrap gap={3}>
              <span>This DockRadar is protected with an API key, so containers can't be loaded without it.</span>
              <Button variant="secondary" onClick={() => setShowKeyPrompt(true)}>
                <KeyIcon className="h-4 w-4 shrink-0" /> Enter API key
              </Button>
            </Flex>
          </Alert>
        )}

        {/* Connection error (the API key banner above already explains a 401) */}
        {error && !authNeeded && (
          <Alert tone="danger" className="mb-4">
            <span className="break-words">{error}</span>
          </Alert>
        )}

        {/* Some hosts offline (all offline is the banner at the top) */}
        {multiHost && offlineHosts.length > 0 && offlineHosts.length < hosts.length && (
          <Alert tone="warning" className="mb-4"
            title={offlineHosts.length === 1 ? '1 host offline.' : `${offlineHosts.length} hosts offline.`}>
            <span className="break-words">
              {offlineHosts.map(h => h.name).join(', ')} - {offlineHosts.length === 1 ? 'its' : 'their'} containers
              show the last known state and can't be updated until the agent reconnects.
            </span>
          </Alert>
        )}

        {/* Info bar */}
        <InfoBar health={health} scanStatus={scanStatus} />

        {/* Toolbar */}
        <Toolbar
          isBusy={isBusy}
          busyLabel={scanStatus?.scanning ? 'Scanning…'
            : scanStatus?.updating || updatingKeys.size > 0 ? 'Updating…' : 'Starting…'}
          selectedCount={selectedCount}
          outdatedCount={outdatedCount}
          visibleCount={visible.length}
          totalCount={containers.length}
          search={search}
          onSearch={setSearch}
          filterOutdated={filterOutdated}
          onFilterOutdated={setFilterOutdated}
          hostFilter={hostFilter}
          onScan={triggerScan}
          onUpdateSelected={() => setConfirmSel(true)}
          onUpdateAll={() => setConfirmAll(true)}
          onSelectAll={() => selectAll(visible)}
          onClearSelection={clearSelection}
          onOpenCompose={openCompose}
          showFirstRunHint={showFirstRunHint}
        />

        {/* Container table */}
        <Card
          title="Containers"
          headingLevel={2}
          padded={false}
          // Compact header: less padding than xedonium's px-5 py-3, slightly smaller title.
          className="overflow-hidden [&>header]:!px-4 [&>header]:!py-1.5 [&>header_h2]:!text-[13px]"
          actions={
            <Flex align="center" gap={2}>
              <HelperText as="span" className="tabular-nums">
                {visible.length} of {containers.length}
              </HelperText>
              <StatusLegend />
            </Flex>
          }
        >

          {/* Host filter - only once more than one Docker host is added */}
          {multiHost && (
            <HostTabs
              hosts={hosts}
              counts={hostCounts}
              total={matching.length}
              value={hostFilter}
              onChange={setHostFilter}
              className="px-2"
            />
          )}

          <ContainerTable
            containers={visible}
            isFiltered={!!search.trim() || filterOutdated || !!hostFilter}
            showHost={multiHost}
            selected={selected}
            isBusy={isBusy}
            scanning={!!scanStatus?.scanning}
            updating={!!scanStatus?.updating}
            updatingKeys={updatingKeys}
            scanningKeys={scanningKeys}
            onScan={c => scanOne(c)}
            composeCli={health?.compose_cli}
            onToggleSelect={toggleSelect}
            onConfirmUpdate={c => setConfirmUpdate(c)}
            onConfirmDelete={c => setConfirmDelete(c)}
            onComposeUpdate={c => setConfirmCompose(c)}
            onShowDetails={openDetail}
            onShowLogs={c => setLogsTarget(c)}
            onShowError={c => setErrorDetail(c)}
            onToggleAutoUpdate={c => setConfirmAuto(c)}
          />
        </Card>

        {/* Progress log - only for user-initiated scans/updates, not on load */}
        <ProgressLog
          messages={scanStatus?.progress ?? []}
          scanning={scanStatus?.scanning}
          updating={scanStatus?.updating}
          visible={logVisible}
          onDismiss={dismissLog}
        />
      </Container>
      )}

      {/* Footer - mt-auto keeps it on the bottom edge when the page is short
          (on Settings, just above the fixed save bar) instead of under the content. */}
      <Container as="footer" maxWidth="max-w-[1400px]" className="mt-auto py-3 text-left text-xs text-app-muted">
        DockRadar{health?.version && ` v${health.version}`}
      </Container>

      {/* ── Dialogs ── */}

      {showKeyPrompt && (
        <Suspense fallback={<Opening what="sign-in" />}>
          <ApiKeyPrompt
            hadKey={authNeeded?.hadKey}
            onClose={() => { keyPromptDismissedRef.current = true; setShowKeyPrompt(false) }}
          />
        </Suspense>
      )}

      {/* Leaving Settings with unsaved changes */}
      <ConfirmDialog
        open={!!pendingNav}
        title="Discard unsaved changes?"
        message="Your changes to the settings haven't been saved."
        confirmLabel="Discard"
        danger
        onConfirm={() => {
          const target = pendingNav
          settingsDirtyRef.current = false
          setPendingNav(null)
          window.location.hash = target
        }}
        onCancel={() => setPendingNav(null)}
      />

      {/* Update single */}
      <ConfirmDialog
        open={!!confirmUpdate}
        title={`Update ${confirmUpdate?.name}?`}
        message={`This will pull the latest image and recreate the container${confirmUpdate && multiHost ? ` on ${confirmUpdate.host_name}` : ''} with its full configuration (ports, mounts, networks, environment, limits, labels).
If the new container doesn't stay running, the old one is restored.`}
        confirmLabel="Update"
        onConfirm={() => { updateOne(confirmUpdate); setConfirmUpdate(null) }}
        onCancel={() => setConfirmUpdate(null)}
      />

      {/* Auto-update: choose a mode to enable, or confirm disabling */}
      <AutoUpdateDialog
        container={confirmAuto}
        hasCompose={!!confirmAuto && composeUsable(confirmAuto)}
        composeService={confirmAuto && composeServiceOf(confirmAuto)}
        composeUnavailable={health?.compose_cli === false}
        onConfirm={(c, mode) => { setAutoUpdate(c, mode); setConfirmAuto(null) }}
        onCancel={() => setConfirmAuto(null)}
        onLinkCompose={c => { setConfirmAuto(null); setAutoAfterLink(containerKey(c)); setLinkContainer(c) }}
      />

      {/* Delete single */}
      <RemoveContainerDialog
        container={confirmDelete}
        containers={containers}
        onConfirm={(c, credentialsHost) => {
          deleteContainer(c, { removeCredentialsFor: credentialsHost })
          setConfirmDelete(null)
        }}
        onCancel={() => setConfirmDelete(null)}
      />

      {/* Update all outdated */}
      <ConfirmDialog
        open={confirmAll}
        title={`Update all ${outdatedCount} outdated container(s)?`}
        message="This will stop, remove, and recreate all outdated containers with their latest images. Original configurations will be preserved."
        confirmLabel="Update All"
        onConfirm={() => { updateAll(); setConfirmAll(false) }}
        onCancel={() => setConfirmAll(false)}
      />

      {/* Update selected */}
      <ConfirmDialog
        open={confirmSel}
        title={`Update ${selectedCount} selected container(s)?`}
        message="This will stop, remove, and recreate every selected container with its latest image - including containers that are already up to date."
        confirmLabel="Update Selected"
        onConfirm={() => { updateSelected(); setConfirmSel(false) }}
        onCancel={() => setConfirmSel(false)}
      />

      {/* Compose update - edit file then run */}
      {confirmCompose && (
        <Suspense fallback={<Opening what="compose update" />}>
          <ComposeUpdateDialog
            container={confirmCompose}
            onConfirm={(c) => { composeUpdateOne(c); setConfirmCompose(null) }}
            onCancel={() => setConfirmCompose(null)}
          />
        </Suspense>
      )}

      {/* Scan error details */}
      {errorDetail && (
        <Suspense fallback={<Opening what="error details" />}>
          <ErrorDetailDialog
            container={errorDetail}
            onClose={() => setErrorDetail(null)}
            onAddCredentials={(host, image) => {
              setErrorDetail(null)
              setRegistryPrefill({ host, image })
              openSettings()
            }}
          />
        </Suspense>
      )}

      {/* Container detail drawer */}
      {detail && (
        <Suspense fallback={<Opening what="container details" />}>
          <ContainerDetailDrawer
            name={detail.name}
            hostId={detail.host_id}
            hostName={multiHost ? detail.host_name : undefined}
            container={detailContainer}
            composeCli={health?.compose_cli}
            isBusy={isBusy}
            onClose={() => setDetail(null)}
            onDirectUpdate={c => { setDetail(null); setConfirmUpdate(c) }}
            onComposeUpdate={c => { setDetail(null); setConfirmCompose(c) }}
            onScan={c => scanOne(c)}
            isScanning={scanningKeys.has(detailKey)}
            onAddCredentials={(host, image) => {
              setDetail(null)
              setRegistryPrefill({ host, image })
              openSettings()
            }}
            onLinkCompose={() => { setLinkContainer(detailContainer); setDetail(null) }}
            onEditCompose={() => {
              const s = detailContainer?.compose_source
              if (s?.file_id) setEditFile({ file_id: s.file_id, filename: s.filename })
              setDetail(null)
            }}
            onComposeChanged={refreshCompose}
          />
        </Suspense>
      )}

      {/* Link a container to a compose file (focused) */}
      {linkContainer && (
        <Suspense fallback={<Opening what="compose link" />}>
          <ComposeLinkDialog
            container={linkContainer}
            onClose={() => setLinkContainer(null)}
            onLinked={async () => { await refreshCompose(); setLinkContainer(null) }}
            onOpenManager={() => { setAutoAfterLink(null); setLinkContainer(null); openCompose() }}
          />
        </Suspense>
      )}

      {/* Edit a linked compose file (focused) */}
      {editFile && (
        <Suspense fallback={<Opening what="compose file editor" />}>
          <Modal
            title={`Edit ${editFile.filename}`}
            size="xl"
            onClose={() => setEditFile(null)}
            ariaLabel={`Edit ${editFile.filename}`}
          >
            <ComposeFileEditor
              file={editFile}
              onSave={() => { refreshCompose(); setEditFile(null) }}
            />
          </Modal>
        </Suspense>
      )}

      {/* Container live log drawer */}
      {logsTarget && (
        <Suspense fallback={<Opening what="live log" />}>
          <ContainerLogsDrawer
            container={logsTarget}
            hostName={multiHost ? logsTarget.host_name : undefined}
            onClose={() => setLogsTarget(null)}
          />
        </Suspense>
      )}

      {/* Toasts */}
      <Toast toasts={toasts} onDismiss={dismissToast} />
    </Stack>
  )
}

export default App
