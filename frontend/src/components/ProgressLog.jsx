import { useEffect, useMemo, useState } from 'react'
import Button from 'xedonium/Button'
import CloseIcon from 'xedonium/icons/Close'
import MaximizeIcon from 'xedonium/icons/Maximize'
import MinimizeIcon from 'xedonium/icons/Minimize'
import TerminalIcon from 'xedonium/icons/Terminal'
import Flex from 'xedonium/Flex'
import Stack from 'xedonium/Stack'
import LogViewer from 'xedonium/LogViewer'
import StatusDot from './StatusDot'

const ProgressLog = ({ messages, scanning, updating, visible = false, onDismiss }) => {
  const [open, setOpen] = useState(false)
  const [fullscreen, setFullscreen] = useState(false)
  const active = scanning || updating
  const logs = useMemo(() => messages.map((message, id) => ({ id, message, level: levelOf(message) })), [messages])

  function close() {
    setOpen(false)
    setFullscreen(false)
  }

  useEffect(() => {
    if (active || messages.length > 0) {
      setOpen(true)
    }
  }, [active, messages.length])

  // Escape leaves full-screen mode (the log itself stays open).
  useEffect(() => {
    if (!fullscreen) return
    const onKey = e => { if (e.key === 'Escape') setFullscreen(false) }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [fullscreen])

  // Only shown when the user started a scan/update (visible) - never on a
  // scan merely detected on page load.
  if (!visible || (!active && messages.length === 0)) return null

  return (
    <>
      {!open && (
        <Button variant="secondary" onClick={() => setOpen(true)}
          className="fixed bottom-4 right-4 z-[40] shadow-lg">
          <TerminalIcon className="h-3.5 w-3.5 shrink-0" />
          <span>{active ? (scanning ? 'Scanning…' : 'Updating…') : 'View log'}</span>
          {active && <StatusDot color="warning" pulse />}
        </Button>
      )}

      {/* Non-modal: no backdrop - the page stays fully interactive. */}
      {open && (
        <Stack gap={0}
          role="complementary" aria-label="Progress log"
          className={`fixed right-0 top-0 h-full w-full border-l border-app-border bg-app-card shadow-2xl ${fullscreen
            ? 'z-[60] max-w-none border-l-0'
            : 'z-[40] max-w-[480px]'}`}
        >
          <Stack gap={0} className="h-full overflow-hidden">
            <Flex align="center" justify="between" gap={0} className="border-b border-app-border px-5 py-4">
              <Flex align="center" gap={2} className="text-app-text">
                <TerminalIcon className={`h-[18px] w-[18px] shrink-0 ${active ? (scanning ? 'text-amber-500' : 'text-emerald-500') : ''}`} />
                <span className="text-sm font-semibold uppercase tracking-widest">
                  {scanning ? 'Scanning…' : updating ? 'Updating…' : 'Progress log'}
                </span>
                {active && <StatusDot color="warning" pulse className="ml-1" />}
              </Flex>

              <Button variant="secondary" onClick={close} aria-label="Close progress log">
                <CloseIcon className="h-4 w-4 shrink-0" />
              </Button>
            </Flex>

            {/* The panel has its own full-screen button, so the viewer's is off. */}
            <LogViewer logs={logs} label="Progress" emptyText={scanning ? 'Starting the scan…' : 'Starting the update…'} fullScreenButton={false}
              fontSize={12} height="100%"
              className="m-2 min-h-0 flex-1 [&>div:first-child]:p-2 [&>div:first-child_button]:!h-7 [&>div:first-child_button]:!py-0 [&>div:first-child_input]:!h-7 [&>div:first-child_input]:!py-1 [&>div:last-child]:flex-1" />

            <Flex align="center" justify="end" gap={3} className="border-t border-app-border px-5 py-4">
              <Button variant="secondary" onClick={() => setFullscreen(f => !f)}
                aria-pressed={fullscreen}>
                {fullscreen ? <MinimizeIcon className="h-3.5 w-3.5 shrink-0" /> : <MaximizeIcon className="h-3.5 w-3.5 shrink-0" />}
                {fullscreen ? 'Exit full screen' : 'Full screen'}
              </Button>
              <Button onClick={() => { close(); onDismiss && onDismiss() }} disabled={active}
                tooltip={active ? 'Available when the current operation finishes' : undefined}>
                Close
              </Button>
            </Flex>
          </Stack>
        </Stack>
      )}
    </>
  )
}

function levelOf(msg) {
  // Outcomes first: a finished line may also mention what it did.
  if (msg.includes('✅') || msg.includes('✓') || msg.includes('up to date')) return 'info'
  if (msg.includes('✗') || msg.includes('failed') || /\berror\b/.test(msg)) return 'error'
  if (msg.includes('⚠') || msg.includes('warn')) return 'warn'
  return 'info'
}

export default ProgressLog
