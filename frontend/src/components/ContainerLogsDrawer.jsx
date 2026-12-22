import { useCallback, useEffect, useRef, useState } from 'react'
import Button from 'xedonium/Button'
import Flex from 'xedonium/Flex'
import Stack from 'xedonium/Stack'
import ToggleButton from 'xedonium/ToggleButton'
import ToggleButtonGroup from 'xedonium/ToggleButtonGroup'
import CloseIcon from 'xedonium/icons/Close'
import MaximizeIcon from 'xedonium/icons/Maximize'
import MinimizeIcon from 'xedonium/icons/Minimize'
import TerminalIcon from 'xedonium/icons/Terminal'
import { api } from '../api/client'
import { BTN, BTN_SM, ICON } from './compact'
import CompactLogViewer from './CompactLogViewer'
import { containerEntry } from './logLines'
import StatusDot from './StatusDot'

const MAX_LINES = 2000
const TAIL = 200
const FLUSH_MS = 100

const REFRESH_MODES = [
  { value: 'live', label: 'Live' },
  { value: '5000', label: '5s' },
  { value: '10000', label: '10s' },
  { value: '30000', label: '30s' },
  { value: '60000', label: '1m' },
  { value: '300000', label: '5m' },
]

/**
 * Slide-over drawer showing container stdout/stderr logs via WebSocket (Live)
 * or configurable polling intervals (5s, 10s, 30s, 1m, 5m).
 */
export default function ContainerLogsDrawer({ container, hostName, onClose }) {
  const [logs, setLogs] = useState([])
  const [mode, setMode] = useState('live')
  const [active, setActive] = useState(false)
  const [paused, setPaused] = useState(false)
  const [error, setError] = useState(null)
  const [fullscreen, setFullscreen] = useState(false)
  const nextIdRef = useRef(1)
  const socketRef = useRef(null)
  const timerRef = useRef(null)
  const pendingRef = useRef([])        // live lines waiting for the next flush
  const flushTimerRef = useRef(null)
  const runRef = useRef(0)             // grows whenever the source changes: late answers are ignored
  const pollRunRef = useRef(null)      // the run whose poll is still waiting
  const lastTimeRef = useRef('')       // time of the newest line received
  const clearedTimeRef = useRef('')    // "Clear" hides everything up to this time

  // Docker's times are fixed-width UTC, so they compare as text.
  const accept = useCallback((entry) => {
    if (!entry.timestamp) return true
    if (entry.timestamp > lastTimeRef.current) lastTimeRef.current = entry.timestamp
    return entry.timestamp > clearedTimeRef.current
  }, [])

  const flush = useCallback(() => {
    clearTimeout(flushTimerRef.current)
    flushTimerRef.current = null
    const lines = pendingRef.current
    if (lines.length === 0) return
    pendingRef.current = []
    setLogs(prev => [...prev, ...lines].slice(-MAX_LINES))
  }, [])

  const stopTransport = useCallback(() => {
    runRef.current++
    socketRef.current?.close()
    socketRef.current = null
    clearInterval(timerRef.current)
    timerRef.current = null
    flush()
  }, [flush])

  const startLive = useCallback(() => {
    if (!container) return
    stopTransport()
    const run = runRef.current
    const current = fn => (...args) => { if (runRef.current === run) fn(...args) }
    setActive(true)
    setError(null)
    setLogs([])
    nextIdRef.current = 1

    socketRef.current = api.openLogsSocket(container, {
      tail: TAIL,
      // Lines are added in batches: a busy container sends hundreds a second,
      // and rendering the list for each one freezes the page.
      onLine: current((line) => {
        const entry = containerEntry(line, nextIdRef.current++)
        if (!accept(entry)) return
        pendingRef.current.push(entry)
        if (pendingRef.current.length > MAX_LINES) pendingRef.current.shift()
        flushTimerRef.current ??= setTimeout(flush, FLUSH_MS)
      }),
      onError: current((msg) => {
        setError(msg)
        setActive(false)
      }),
      onDone: current(() => setActive(false)),
    })
  }, [container, stopTransport, accept, flush])

  const pollOnce = useCallback(async () => {
    const run = runRef.current
    if (!container || pollRunRef.current === run) return
    pollRunRef.current = run
    try {
      const res = await api.fetchLogs(container, { tail: TAIL })
      if (runRef.current !== run) return
      setError(null)
      setLogs((res?.lines ?? []).map((line, i) => containerEntry(line, i + 1)).filter(accept))
    } catch (err) {
      if (runRef.current === run) setError(err?.message || 'Failed to fetch logs')
    } finally {
      if (pollRunRef.current === run) pollRunRef.current = null
    }
  }, [container, accept])

  // Another container: nothing of the previous one stays.
  useEffect(() => {
    setLogs([])
    setError(null)
    lastTimeRef.current = ''
    clearedTimeRef.current = ''
  }, [container])

  useEffect(() => {
    if (!container || paused) {
      stopTransport()
      setActive(false)
      return
    }
    if (mode === 'live') {
      startLive()
      return stopTransport
    }
    stopTransport()
    setActive(true)
    pollOnce()
    const ms = Number(mode)
    timerRef.current = setInterval(pollOnce, ms)
    return stopTransport
  }, [container, mode, paused, startLive, pollOnce, stopTransport])

  useEffect(() => {
    const onKey = (e) => {
      if (e.key !== 'Escape') return
      if (fullscreen) setFullscreen(false)
      else onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [fullscreen, onClose])

  if (!container) return null

  const togglePause = () => {
    setPaused(p => !p)
  }

  const clear = () => {
    clearedTimeRef.current = lastTimeRef.current
    pendingRef.current = []
    setLogs([])
  }

  return (
    <Stack gap={0}
      role="complementary" aria-label={`Live log for ${container.name}`}
      className={`fixed right-0 top-0 h-full w-full border-l border-app-border bg-app-card shadow-2xl ${
        fullscreen ? 'z-[60] max-w-none border-l-0' : 'z-[50] max-w-[680px]'
      }`}
    >
      <Stack gap={0} className="h-full overflow-hidden">
        <Flex align="center" justify="between" gap={2} className="border-b border-app-border px-3 py-2">
          <Flex align="center" gap={2} className="min-w-0 text-app-text">
            <TerminalIcon className={`h-[18px] w-[18px] shrink-0 ${active ? 'text-emerald-500' : 'text-app-muted'}`} />
            <span className="truncate text-sm font-semibold uppercase tracking-widest">
              {container.name}
            </span>
            {hostName && (
              <span className="shrink-0 text-xs font-normal text-app-muted">
                ({hostName})
              </span>
            )}
            <StatusDot
              color={active ? 'success' : error ? 'error' : 'muted'}
              pulse={active && mode === 'live'}
              className="ml-1 shrink-0"
            />
          </Flex>

          <Flex align="center" gap={2} className="shrink-0">
            <ToggleButtonGroup
              exclusive
              aria-label="Log refresh mode"
              value={mode}
              onChange={(v) => { if (v) { setPaused(false); setMode(v) } }}
            >
              {REFRESH_MODES.map(opt => (
                <ToggleButton key={opt.value} value={opt.value} className="!h-7 !px-2 !py-0 text-xs">
                  {opt.label}
                </ToggleButton>
              ))}
            </ToggleButtonGroup>

            <Button variant="secondary" onClick={onClose} className={BTN_SM} aria-label="Close live log">
              <CloseIcon className="h-4 w-4 shrink-0" />
            </Button>
          </Flex>
        </Flex>

        {error && (
          <Stack gap={0} className="border-b border-red-500/30 bg-red-500/10 px-4 py-2 text-xs text-red-400">
            {error}
          </Stack>
        )}

        <CompactLogViewer
          logs={logs}
          label={`Live log for ${container.name}`}
          emptyText={active ? 'Waiting for log output…' : 'No log output'}
          onClear={clear}
        />

        <Flex align="center" justify="between" gap={2} className="border-t border-app-border px-3 py-2">
          <Flex align="center" gap={2}>
            <Button variant="secondary" onClick={togglePause} className={BTN}>
              {paused ? 'Resume' : 'Pause'}
            </Button>
            {mode !== 'live' && (
              <Button variant="secondary" onClick={pollOnce} className={BTN}>
                Refresh
              </Button>
            )}
            {mode === 'live' && !active && !paused && (
              <Button variant="secondary" onClick={startLive} className={BTN}>
                Reconnect
              </Button>
            )}
          </Flex>
          <Flex align="center" gap={2}>
            <Button variant="secondary" onClick={() => setFullscreen(f => !f)} className={BTN} aria-pressed={fullscreen}>
              {fullscreen ? <MinimizeIcon className={ICON} /> : <MaximizeIcon className={ICON} />}
              {fullscreen ? 'Exit full screen' : 'Full screen'}
            </Button>
            <Button onClick={onClose} className={BTN}>Close</Button>
          </Flex>
        </Flex>
      </Stack>
    </Stack>
  )
}
