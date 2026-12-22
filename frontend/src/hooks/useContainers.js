import { useCallback, useEffect, useRef, useState } from 'react'
import { api, composeApi, CONNECTION_EVENT, containerKey, hostsApi, registriesApi, registryHostOf } from '../api/client'

/**
 * Central data hook.
 * Manages container list, scan state, selected rows, and polling.
 */
export function useContainers() {
  const [containers, setContainers]   = useState([])
  const [scanStatus, setScanStatus]   = useState(null)   // { scanning, updating, log, ... }
  const [health, setHealth]           = useState(null)
  // Why API calls aren't reaching DockRadar (a CONNECTION_PROBLEMS key), or null.
  const [connectionProblem, setConnectionProblem] = useState(null)
  const [selected, setSelected]       = useState(new Set())
  const [loading, setLoading]         = useState(false)
  // True until the first health + containers fetch resolves - drives the
  // full-page loader so the UI isn't blank (or a misleading "no containers").
  const [initialLoading, setInitialLoading] = useState(true)
  const [error, setError]             = useState(null)
  const [toasts, setToasts]           = useState([])     // [{ id, msg, type }]
  // Containers (containerKey: host + name) with an update in flight - drives the per-row loader.
  const [updatingKeys, setUpdatingKeys] = useState(new Set())
  // Containers being checked on their own (row "Scan image").
  const [scanningKeys, setScanningKeys] = useState(new Set())
  // Docker hosts (GET /api/hosts): the Host column, filter and banners use them.
  const [hosts, setHosts] = useState([])
  // Whether the Progress Log should be shown. Only user-initiated scans/updates
  // open it - a scan detected on page load (e.g. the startup scan) does not.
  const [logVisible, setLogVisible] = useState(false)
  const pollRef                        = useRef(null)
  // True while a single-container update request is waiting for its answer.
  const updateRequestRef               = useRef(false)
  // Health refreshes in flight: the 30 s timer skips a tick while one is
  // still waiting, so a slow network doesn't pile up requests.
  const healthInFlightRef              = useRef(0)
  const toastTimersRef                 = useRef(new Map())  // id → timeout

  // ── Toast helpers - stacked, max 4, independent timers ────────────────────
  const dismissToast = useCallback((id) => {
    clearTimeout(toastTimersRef.current.get(id))
    toastTimersRef.current.delete(id)
    setToasts(prev => prev.filter(t => t.id !== id))
  }, [])

  const notify = useCallback((msg, type = 'info') => {
    const id = `${Date.now()}-${Math.random().toString(36).slice(2, 7)}`
    setToasts(prev => [...prev.slice(-3), { id, msg, type }])
    toastTimersRef.current.set(id, setTimeout(() => dismissToast(id), 4000))
  }, [dismissToast])

  // ── Fetch health ──────────────────────────────────────────────────────────
  const fetchHealth = useCallback(async () => {
    healthInFlightRef.current++
    try {
      try {
        const h = await api.health()
        setHealth(h)
      } catch {
        setHealth(null)
      }
      try {
        setHosts((await hostsApi.list()).hosts ?? [])
      } catch { /* keep the last list */ }
    } finally {
      healthInFlightRef.current--
    }
  }, [])

  // ── Fetch containers ──────────────────────────────────────────────────────
  const fetchContainers = useCallback(async () => {
    try {
      const data = await api.listContainers()
      setContainers(data)
      setError(null)
    } catch (e) {
      if (!e.connection) setError(e.message)   // the connection banner covers those
    }
  }, [])

  // ── Connection to DockRadar ───────────────────────────────────────────────
  useEffect(() => {
    const onConnection = (e) => setConnectionProblem(e.detail)
    window.addEventListener(CONNECTION_EVENT, onConnection)
    return () => window.removeEventListener(CONNECTION_EVENT, onConnection)
  }, [])

  const retryConnection = useCallback(
    () => Promise.all([fetchHealth(), fetchContainers()]), [fetchHealth, fetchContainers])

  // Check again every 5 s until health is back, not just at the next 30 s
  // refresh. An expired session waits for the user instead.
  const retrying = connectionProblem ? connectionProblem !== 'session' : !health
  useEffect(() => {
    if (!retrying) return
    const timer = setInterval(() => {
      if (healthInFlightRef.current === 0) fetchHealth()
    }, 5000)
    return () => clearInterval(timer)
  }, [retrying, fetchHealth])

  // Once reconnected, reload the list that couldn't be fetched meanwhile.
  const wasDisconnectedRef = useRef(false)
  useEffect(() => {
    if (wasDisconnectedRef.current && !connectionProblem) fetchContainers()
    wasDisconnectedRef.current = !!connectionProblem
  }, [connectionProblem, fetchContainers])

  // ── Poll scan status while busy ───────────────────────────────────────────
  const startPolling = useCallback(() => {
    if (pollRef.current) return
    let timer = null
    let inFlight = false   // skip ticks while the last status call is still waiting
    const tick = async () => {
      if (inFlight) return
      inFlight = true
      try {
        const s = await api.scanStatus()
        if (pollRef.current !== timer) return   // polling stopped meanwhile: a late answer would undo the final state
        const idle = !s.scanning && !s.updating
        // The hub may not have picked up the update yet: keep polling.
        if (idle && updateRequestRef.current) return
        setScanStatus(s)
        if (idle) {
          clearInterval(pollRef.current)
          pollRef.current = null
          await fetchContainers()
          await fetchHealth()
          setUpdatingKeys(new Set())
        }
      } catch { /* ignore */ } finally {
        inFlight = false
      }
    }
    timer = setInterval(tick, 1500)
    pollRef.current = timer
    tick()
  }, [fetchContainers, fetchHealth])

  // ── Initial load ──────────────────────────────────────────────────────────
  useEffect(() => {
    ;(async () => {
      await Promise.all([fetchHealth(), fetchContainers()])
      // Reflect an already-running backend scan (e.g. the scan DockRadar kicks
      // off on startup) so the UI shows it as busy instead of idle.
      try {
        const s = await api.scanStatus()
        setScanStatus(s)
        if (s.scanning || s.updating) startPolling()
      } catch { /* ignore */ }
      setInitialLoading(false)
    })()
    // Refresh health every 30s
    const hInterval = setInterval(() => {
      if (healthInFlightRef.current === 0) fetchHealth()
    }, 30_000)
    const timers = toastTimersRef.current
    return () => {
      clearInterval(hInterval)
      if (pollRef.current) clearInterval(pollRef.current)
      timers.forEach(clearTimeout)
      timers.clear()
    }
  }, [fetchHealth, fetchContainers, startPolling])

  // ── Actions ───────────────────────────────────────────────────────────────
  const triggerScan = useCallback(async () => {
    try {
      setLoading(true)
      setLogVisible(true)
      await api.triggerScan()
      notify('Scan started…', 'info')
      setScanStatus(({ scanning: true }))
      startPolling()
    } catch (e) {
      notify(e.message, 'error')
    } finally {
      setLoading(false)
    }
  }, [notify, startPolling])

  const updateOne = useCallback(async (c) => {
    const { name } = c
    setLoading(true)
    setScanStatus({ scanning: false, updating: true, log: [] })
    setLogVisible(true)
    setUpdatingKeys(new Set([containerKey(c)]))
    updateRequestRef.current = true
    startPolling()
    try {
      notify(`Updating ${name}…`, 'info')
      const result = await api.updateOne(c)
      if (result.success) {
        notify(`✓ ${name} updated successfully`, 'success')
      } else {
        notify(`✗ ${name}: ${result.error}`, 'error')
      }
      await fetchContainers()
    } catch (e) {
      notify(e.message, 'error')
    } finally {
      updateRequestRef.current = false
      if (pollRef.current) {
        clearInterval(pollRef.current)
        pollRef.current = null
      }
      try {
        setScanStatus(await api.scanStatus())
      } catch { /* ignore */ }
      setLoading(false)
      setUpdatingKeys(new Set())
    }
  }, [notify, fetchContainers, startPolling])

  const updateSelected = useCallback(async () => {
    // `selected` holds container ids, which are unique across hosts.
    const targets = containers.filter(c => selected.has(c.id))
    if (targets.length === 0) { notify('No containers selected', 'warning'); return }
    try {
      await api.updateSelected(targets.map(c => c.id))
      notify(`Updating ${targets.length} container(s)…`, 'info')
      setScanStatus({ scanning: false, updating: true, log: [] })
      setLogVisible(true)
      setUpdatingKeys(new Set(targets.map(containerKey)))
      setSelected(new Set())
      startPolling()
    } catch (e) {
      notify(e.message, 'error')
      setUpdatingKeys(new Set())
    }
  }, [containers, selected, notify, startPolling])

  const updateAll = useCallback(async () => {
    try {
      const res = await api.updateAll()
      if (res.containers?.length === 0) {
        notify('No outdated containers found', 'info')
        return
      }
      notify(`Updating ${res.containers.length} container(s)…`, 'info')
      setScanStatus({ scanning: false, updating: true, log: [] })
      setLogVisible(true)
      // The answer lists names; mark the outdated containers carrying them.
      const names = new Set(res.containers)
      setUpdatingKeys(new Set(containers
        .filter(c => c.update_status === 'update_available' && names.has(c.name))
        .map(containerKey)))
      startPolling()
    } catch (e) {
      notify(e.message, 'error')
      setUpdatingKeys(new Set())
    }
  }, [containers, notify, startPolling])

  const composeUpdateOne = useCallback(async (c) => {
    try {
      notify(`Starting compose update for ${c.name}…`, 'info')
      setScanStatus({ scanning: false, updating: true, log: [] })
      setLogVisible(true)
      setUpdatingKeys(new Set([containerKey(c)]))
      await composeApi.updateViaCompose(c)
      startPolling()
    } catch (e) {
      notify(e.message, 'error')
      setUpdatingKeys(new Set())
    }
  }, [notify, startPolling])

  // ── Single-container scan ─────────────────────────────────────────────────
  // Checks one container against its registry now (no cache) and patches its
  // row in place - used by the row menu and after saving registry credentials.
  const scanOne = useCallback(async (target, { quiet = false } = {}) => {
    const { name } = target
    const key = containerKey(target)
    setScanningKeys(prev => new Set(prev).add(key))
    try {
      const updated = await api.scanContainer(target)
      setContainers(prev => prev.map(c => (containerKey(c) === key ? updated : c)))
      if (!quiet) {
        const msg = {
          update_available: [`${name}: update available (${updated.latest_tag})`, 'warning'],
          up_to_date:       [`${name}: up to date`, 'success'],
          error:            [`${name}: ${updated.error_message || 'check failed'}`, 'error'],
        }[updated.update_status] ?? [`${name}: status unknown`, 'info']
        notify(...msg)
      }
      return updated
    } catch (e) {
      if (!quiet) notify(e.message, 'error')
      return null
    } finally {
      setScanningKeys(prev => { const next = new Set(prev); next.delete(key); return next })
    }
  }, [notify])

  // ── Auto-update ───────────────────────────────────────────────────────────
  /** Turn a container's auto-update on ('pull' | 'compose') or 'off'; patches its row. */
  const setAutoUpdate = useCallback(async (target, mode) => {
    const key = containerKey(target)
    try {
      const updated = await api.setAutoUpdate(target, mode)
      setContainers(prev => prev.map(c => (containerKey(c) === key ? updated : c)))
      notify(mode === 'off'
        ? `${target.name}: auto-update off`
        : `${target.name}: auto-update on (${mode === 'compose' ? 'via compose' : 'pull + recreate'}) - applied after each scan`,
      'success')
      return updated
    } catch (e) {
      notify(e.message, 'error')
      return null
    }
  }, [notify])

  /** Rescan every container whose image comes from `host` (after its credentials change). */
  const scanRegistry = useCallback(async (host) => {
    const targets = containers.filter(c => registryHostOf(c.repository) === host)
    if (!targets.length) return
    const results = []
    for (const c of targets) results.push(await scanOne(c, { quiet: true }))
    const ok = results.filter(r => r && r.update_status !== 'error').length
    const failed = targets.length - ok
    notify(
      failed
        ? `Rescanned ${targets.length} image(s) from ${host}: ${failed} still failing - open the error for details.`
        : `Rescanned ${targets.length} image(s) from ${host} - all checked.`,
      failed ? 'warning' : 'success',
    )
  }, [containers, scanOne, notify])

  /** Remove a container; with `removeCredentialsFor`, also drop that
   *  registry's saved credentials (only once the container is gone). */
  const deleteContainer = useCallback(async (c, { removeCredentialsFor = null } = {}) => {
    const { name } = c
    try {
      await api.deleteContainer(c)
      notify(`${name} removed`, 'success')
    } catch (e) {
      notify(e.message, 'error')
      return
    }
    if (removeCredentialsFor) {
      try {
        await registriesApi.remove(removeCredentialsFor)
        notify(`Credentials for ${removeCredentialsFor} removed`, 'success')
      } catch (e) {
        notify(`${name} was removed, but its registry credentials weren't: ${e.message}`, 'error')
      }
    }
    await fetchContainers()
  }, [notify, fetchContainers])

  const testEmail = useCallback(async () => {
    try {
      const res = await api.testEmail()
      notify(res.message, res.success ? 'success' : 'error')
    } catch (e) {
      notify(e.message, 'error')
    }
  }, [notify])

  // ── Selection helpers ─────────────────────────────────────────────────────
  const toggleSelect = useCallback((id) => {
    setSelected(prev => {
      const next = new Set(prev)
      next.has(id) ? next.delete(id) : next.add(id)
      return next
    })
  }, [])

  const selectAll = useCallback((visibleContainers) => {
    setSelected(new Set(visibleContainers.map(c => c.id)))
  }, [])

  const clearSelection = useCallback(() => setSelected(new Set()), [])

  // ── Derived ───────────────────────────────────────────────────────────────
  const isBusy = scanStatus?.scanning || scanStatus?.updating || loading

  return {
    containers,
    scanStatus,
    health,
    connectionProblem,
    retryConnection,
    selected,
    loading,
    initialLoading,
    isBusy,
    logVisible,
    dismissLog: () => setLogVisible(false),
    error,
    toasts,
    dismissToast,
    updatingKeys,
    scanningKeys,
    hosts,
    // actions
    triggerScan,
    scanOne,
    scanRegistry,
    setAutoUpdate,
    updateOne,
    updateSelected,
    updateAll,
    deleteContainer,
    testEmail,
    toggleSelect,
    selectAll,
    clearSelection,
    fetchContainers,
    fetchHealth,
    notify,
    composeUpdateOne,
  }
}
