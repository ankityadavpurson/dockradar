import { useCallback, useEffect, useRef, useState } from 'react'
import Button from 'xedonium/Button'
import Flex from 'xedonium/Flex'
import LogViewer from 'xedonium/LogViewer'
import Stack from 'xedonium/Stack'
import ToggleButton from 'xedonium/ToggleButton'
import ToggleButtonGroup from 'xedonium/ToggleButtonGroup'
import CloseIcon from 'xedonium/icons/Close'
import MaximizeIcon from 'xedonium/icons/Maximize'
import MinimizeIcon from 'xedonium/icons/Minimize'
import TerminalIcon from 'xedonium/icons/Terminal'
import { api } from '../api/client'
import StatusDot from './StatusDot'

const MAX_LINES = 2000
const TIMESTAMPS_KEY = 'dockradar.logs.showTimestamps'

const REFRESH_MODES = [
  { value: 'live', label: 'Live' },
  { value: '5000', label: '5s' },
  { value: '10000', label: '10s' },
  { value: '30000', label: '30s' },
  { value: '60000', label: '1m' },
  { value: '300000', label: '5m' },
]

const TS_RE = /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2}))\s+(.*)$/

function parseLine(raw, id) {
  let timestamp
  let message = raw
  const m = TS_RE.exec(raw)
  if (m) {
    timestamp = m[1]
    message = m[2]
  }
  return { id, timestamp, message, level: levelOf(message) }
}

function levelOf(msg) {
  const lower = msg.toLowerCase()
  if (/\b(err|error|fatal|panic|exception)\b/.test(lower)) return 'error'
  if (/\b(warn|warning)\b/.test(lower)) return 'warn'
  if (/\b(debug|trace)\b/.test(lower)) return 'debug'
  return 'info'
}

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
  const [showTimestamps, setShowTimestamps] = useState(
    () => localStorage.getItem(TIMESTAMPS_KEY) !== 'false',
  )
  const nextIdRef = useRef(1)
  const socketRef = useRef(null)
  const timerRef = useRef(null)

  const stopTransport = useCallback(() => {
    socketRef.current?.close()
    socketRef.current = null
    if (timerRef.current) {
      clearInterval(timerRef.current)
      timerRef.current = null
    }
  }, [])

  const startLive = useCallback(() => {
    if (!container) return
    stopTransport()
    setActive(true)
    setError(null)
    setLogs([])
    nextIdRef.current = 1

    socketRef.current = api.openLogsSocket(container, {
      tail: 200,
      onOpen: () => setActive(true),
      onLine: (line) => {
        const entry = parseLine(line, nextIdRef.current++)
        setLogs(prev => (prev.length >= MAX_LINES ? [...prev.slice(-(MAX_LINES - 1)), entry] : [...prev, entry]))
      },
      onError: (msg) => {
        setError(msg)
        setActive(false)
      },
      onDone: () => {
        setActive(false)
      },
    })
  }, [container, stopTransport])

  const pollOnce = useCallback(async () => {
    if (!container) return
    try {
      const res = await api.fetchLogs(container, { tail: 200 })
      const lines = res?.lines ?? []
      setError(null)
      setLogs(lines.map((line, i) => parseLine(line, i + 1)))
    } catch (err) {
      setError(err?.message || 'Failed to fetch logs')
    }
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

  const toggleTimestamps = (next) => {
    setShowTimestamps(next)
    localStorage.setItem(TIMESTAMPS_KEY, String(next))
  }

  const visibleLogs = showTimestamps ? logs : logs.map(({ timestamp, ...rest }) => rest)

  return (
    <Stack gap={0}
      role="complementary" aria-label={`Live log for ${container.name}`}
      className={`fixed right-0 top-0 h-full w-full border-l border-app-border bg-app-card shadow-2xl ${
        fullscreen ? 'z-[60] max-w-none border-l-0' : 'z-[50] max-w-[680px]'
      }`}
    >
      <Stack gap={0} className="h-full overflow-hidden">
        <Flex align="center" justify="between" gap={2} className="border-b border-app-border px-5 py-3">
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

            <Button variant="secondary" onClick={onClose} aria-label="Close live log">
              <CloseIcon className="h-4 w-4 shrink-0" />
            </Button>
          </Flex>
        </Flex>

        {error && (
          <Stack gap={0} className="border-b border-red-500/30 bg-red-500/10 px-4 py-2 text-xs text-red-400">
            {error}
          </Stack>
        )}

        <LogViewer
          logs={visibleLogs}
          toolbarEnd={
            <ToggleButton
              selected={showTimestamps}
              onChange={toggleTimestamps}
              aria-label="Show timestamps"
              className="!h-7 !px-2 !py-0 text-xs"
            >
              Timestamps
            </ToggleButton>
          }
          label={`Live log for ${container.name}`}
          emptyText={active ? 'Waiting for log output…' : 'No log output'}
          fullScreenButton={false}
          onClear={() => setLogs([])}
          fontSize={12}
          height="100%"
          className="m-2 min-h-0 flex-1 [&>div:first-child]:p-2 [&>div:first-child_button]:!h-7 [&>div:first-child_button]:!py-0 [&>div:first-child_input]:!h-7 [&>div:first-child_input]:!py-1 [&>div:last-child]:flex-1 [&_ul>li]:!border-t-0 [&_ul>li]:!py-0.5"
        />

        <Flex align="center" justify="between" gap={3} className="border-t border-app-border px-5 py-3">
          <Flex align="center" gap={2}>
            <Button variant="secondary" onClick={togglePause}>
              {paused ? 'Resume' : 'Pause'}
            </Button>
            {mode !== 'live' && (
              <Button variant="secondary" onClick={pollOnce}>
                Refresh
              </Button>
            )}
            {mode === 'live' && !active && !paused && (
              <Button variant="secondary" onClick={startLive}>
                Reconnect
              </Button>
            )}
          </Flex>
          <Flex align="center" gap={2}>
            <Button variant="secondary" onClick={() => setFullscreen(f => !f)} aria-pressed={fullscreen}>
              {fullscreen ? <MinimizeIcon className="h-3.5 w-3.5 shrink-0" /> : <MaximizeIcon className="h-3.5 w-3.5 shrink-0" />}
              {fullscreen ? 'Exit full screen' : 'Full screen'}
            </Button>
            <Button onClick={onClose}>Close</Button>
          </Flex>
        </Flex>
      </Stack>
    </Stack>
  )
}
