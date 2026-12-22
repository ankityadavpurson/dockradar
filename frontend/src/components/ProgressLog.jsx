import { useEffect, useMemo, useState } from 'react'
import Button from 'xedonium/Button'
import CloseIcon from 'xedonium/icons/Close'
import MaximizeIcon from 'xedonium/icons/Maximize'
import MinimizeIcon from 'xedonium/icons/Minimize'
import TerminalIcon from 'xedonium/icons/Terminal'
import Flex from 'xedonium/Flex'
import Stack from 'xedonium/Stack'
import { BTN, BTN_SM, ICON } from './compact'
import CompactLogViewer from './CompactLogViewer'
import { progressLevel } from './logLines'
import StatusDot from './StatusDot'

const ProgressLog = ({ lines, scanning, updating, visible = false, onDismiss }) => {
  const [open, setOpen] = useState(false)
  const [fullscreen, setFullscreen] = useState(false)
  const active = scanning || updating
  const logs = useMemo(() => lines.map(({ id, time, message }) => ({
    id, message, timestamp: time, level: progressLevel(message),
  })), [lines])

  function close() {
    setOpen(false)
    setFullscreen(false)
  }

  // Open when a run starts, not on every new line: closing the panel during a
  // run keeps it closed ("View log" brings it back).
  useEffect(() => {
    if (visible && active) setOpen(true)
  }, [visible, active])

  // Escape leaves full-screen mode (the log itself stays open).
  useEffect(() => {
    if (!fullscreen) return
    const onKey = e => { if (e.key === 'Escape') setFullscreen(false) }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [fullscreen])

  // Only shown when the user started a scan/update (visible) - never on a
  // scan merely detected on page load.
  if (!visible || (!active && lines.length === 0)) return null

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
            : 'z-[40] max-w-[680px]'}`}
        >
          <Stack gap={0} className="h-full overflow-hidden">
            <Flex align="center" justify="between" gap={2} className="border-b border-app-border px-3 py-2">
              <Flex align="center" gap={2} className="text-app-text">
                <TerminalIcon className={`h-[18px] w-[18px] shrink-0 ${active ? (scanning ? 'text-amber-500' : 'text-emerald-500') : ''}`} />
                <span className="text-sm font-semibold uppercase tracking-widest">
                  {scanning ? 'Scanning…' : updating ? 'Updating…' : 'Progress log'}
                </span>
                {active && <StatusDot color="warning" pulse className="ml-1" />}
              </Flex>

              <Button variant="secondary" onClick={close} className={BTN_SM} aria-label="Close progress log">
                <CloseIcon className="h-4 w-4 shrink-0" />
              </Button>
            </Flex>

            <CompactLogViewer logs={logs} label="Progress"
              emptyText={scanning ? 'Starting the scan…' : 'Starting the update…'} />

            <Flex align="center" justify="end" gap={2} className="border-t border-app-border px-3 py-2">
              <Button variant="secondary" onClick={() => setFullscreen(f => !f)} className={BTN}
                aria-pressed={fullscreen}>
                {fullscreen ? <MinimizeIcon className={ICON} /> : <MaximizeIcon className={ICON} />}
                {fullscreen ? 'Exit full screen' : 'Full screen'}
              </Button>
              <Button onClick={() => { close(); onDismiss && onDismiss() }} disabled={active} className={BTN}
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

export default ProgressLog
