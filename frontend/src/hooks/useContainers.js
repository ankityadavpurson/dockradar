import { useCallback, useEffect, useRef, useState } from 'react'
import { api, composeApi, registriesApi, registryHostOf } from '../api/client'

/**
 * Central data hook.
 * Manages container list, scan state, selected rows, and polling.
 */
export function useContainers() {
  const [containers, setContainers]   = useState([])
  const [scanStatus, setScanStatus]   = useState(null)   // { scanning, updating, progress, ... }
  const [health, setHealth]           = useState(null)
  const [selected, setSelected]       = useState(new Set())
  const [loading, setLoading]         = useState(false)
  // True until the first health + containers fetch resolves - drives the
  // full-page loader so the UI isn't blank (or a misleading "no containers").
  const [initialLoading, setInitialLoading] = useState(true)
  const [error, setError]             = useState(null)
  const [toasts, setToasts]           = useState([])     // [{ id, msg, type }]
  // Names of containers with an update in flight - drives the per-row loader.
  const [updatingNames, setUpdatingNames] = useState(new Set())
  // Names of containers being checked on their own (row "Scan image").
  const [scanningNames, setScanningNames] = useState(new Set())
  // Whether the Progress Log should be shown. Only user-initiated scans/updates
  // open it - a scan detected on page load (e.g. the startup scan) does not.
  const [logVisible, setLogVisible] = useState(false)
  // compose associations: { container_name -> { file_id, service_name, filename } }
  const [associations, setAssociations]   = useState({})
  const pollRef                        = useRef(null)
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
    try {
      const h = await api.health()
      setHealth(h)
    } catch {
      setHealth(null)
    }
  }, [])

  // ── Fetch containers ──────────────────────────────────────────────────────
  const fetchContainers = useCallback(async () => {
    try {
      const data = await api.listContainers()
      setContainers(data)
      setError(null)
    } catch (e) {
      setError(e.message)
    }
  }, [])


  // ── Fetch compose associations ────────────────────────────────────────────
  const fetchAssociations = useCallback(async () => {
    try {
      const list = await composeApi.associations()
      const map = {}
      for (const a of list) map[a.container_name] = a
      setAssociations(map)
    } catch { /* ignore */ }
  }, [])

  // ── Poll scan status while busy ───────────────────────────────────────────
  const startPolling = useCallback(() => {
    if (pollRef.current) return
    pollRef.current = setInterval(async () => {
      try {
        const s = await api.scanStatus()
        setScanStatus(s)
        if (!s.scanning && !s.updating) {
          clearInterval(pollRef.current)
          pollRef.current = null
          await fetchContainers()
          await fetchHealth()
          setUpdatingNames(new Set())
        }
      } catch { /* ignore */ }
    }, 1500)
  }, [fetchContainers, fetchHealth])

  // ── Initial load ──────────────────────────────────────────────────────────
  useEffect(() => {
    ;(async () => {
      await Promise.all([fetchHealth(), fetchContainers(), fetchAssociations()])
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
    const hInterval = setInterval(fetchHealth, 30_000)
    const timers = toastTimersRef.current
    return () => {
      clearInterval(hInterval)
      if (pollRef.current) clearInterval(pollRef.current)
      timers.forEach(clearTimeout)
      timers.clear()
    }
  }, [fetchHealth, fetchContainers, fetchAssociations, startPolling])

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

  const updateOne = useCallback(async (name) => {
    setLoading(true)
    setLogVisible(true)
    setUpdatingNames(new Set([name]))
    try {
      notify(`Updating ${name}…`, 'info')
      const result = await api.updateOne(name)
      if (result.success) {
        notify(`✓ ${name} updated successfully`, 'success')
      } else {
        notify(`✗ ${name}: ${result.error}`, 'error')
      }
      await fetchContainers()
    } catch (e) {
      notify(e.message, 'error')
    } finally {
      setLoading(false)
      setUpdatingNames(new Set())
    }
  }, [notify, fetchContainers])

  const updateSelected = useCallback(async () => {
    // `selected` holds container ids (used for row selection); the API expects names.
    const names = containers.filter(c => selected.has(c.id)).map(c => c.name)
    if (names.length === 0) { notify('No containers selected', 'warning'); return }
    try {
      await api.updateSelected(names)
      notify(`Updating ${names.length} container(s)…`, 'info')
      setLogVisible(true)
      setUpdatingNames(new Set(names))
      setSelected(new Set())
      startPolling()
    } catch (e) {
      notify(e.message, 'error')
      setUpdatingNames(new Set())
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
      setLogVisible(true)
      setUpdatingNames(new Set(res.containers))
      startPolling()
    } catch (e) {
      notify(e.message, 'error')
      setUpdatingNames(new Set())
    }
  }, [notify, startPolling])

  const composeUpdateOne = useCallback(async (name) => {
    try {
      notify(`Starting compose update for ${name}…`, 'info')
      setLogVisible(true)
      setUpdatingNames(new Set([name]))
      await composeApi.updateViaCompose(name)
      startPolling()
    } catch (e) {
      notify(e.message, 'error')
      setUpdatingNames(new Set())
    }
  }, [notify, startPolling])

  // ── Single-container scan ─────────────────────────────────────────────────
  // Checks one container against its registry now (no cache) and patches its
  // row in place - used by the row menu and after saving registry credentials.
  const scanOne = useCallback(async (name, { quiet = false } = {}) => {
    setScanningNames(prev => new Set(prev).add(name))
    try {
      const updated = await api.scanContainer(name)
      setContainers(prev => prev.map(c => (c.name === name ? updated : c)))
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
      setScanningNames(prev => { const next = new Set(prev); next.delete(name); return next })
    }
  }, [notify])

  /** Rescan every container whose image comes from `host` (after its credentials change). */
  const scanRegistry = useCallback(async (host) => {
    const targets = containers.filter(c => registryHostOf(c.repository) === host)
    if (!targets.length) return
    const results = []
    for (const c of targets) results.push(await scanOne(c.name, { quiet: true }))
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
  const deleteContainer = useCallback(async (name, { removeCredentialsFor = null } = {}) => {
    try {
      await api.deleteContainer(name)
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
    selected,
    loading,
    initialLoading,
    isBusy,
    logVisible,
    dismissLog: () => setLogVisible(false),
    error,
    toasts,
    dismissToast,
    updatingNames,
    scanningNames,
    // actions
    triggerScan,
    scanOne,
    scanRegistry,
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
    associations,
    fetchAssociations,
    composeUpdateOne,
  }
}
