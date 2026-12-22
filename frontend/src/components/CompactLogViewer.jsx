import { useState } from 'react'
import LogViewer from 'xedonium/LogViewer'
import ToggleButton from 'xedonium/ToggleButton'

// Shared by the container logs and the progress log; off until turned on.
const TIMESTAMPS_KEY = 'dockradar.logs.showTimestamps'

function savedTimestamps() {
  try { return localStorage.getItem(TIMESTAMPS_KEY) === 'true' } catch { return false }
}

// density="compact" covers the rows; the toolbar has no compact size, so its
// 38 px controls are brought down to 28 px here.
const TOOLBAR = '[&>div:first-child]:gap-2 [&>div:first-child]:p-1.5 [&>div:first-child_button]:!h-7 [&>div:first-child_button]:!px-2 [&>div:first-child_button]:!py-0 [&>div:first-child_button]:!text-xs [&>div:first-child_input]:!h-7 [&>div:first-child_input]:!py-0 [&>div:first-child_input]:!text-xs'

// Rows collapse runs of spaces by default; logs need their indentation.
const MESSAGE = '[&_li>div>span:last-child]:whitespace-pre-wrap'

/** xedonium LogViewer that fills its panel, in compact rows, with a Timestamps
 *  toggle. The panels have their own full-screen button, so the viewer's is off. */
export default function CompactLogViewer(props) {
  const [showTimestamps, setShowTimestamps] = useState(savedTimestamps)

  const toggle = (next) => {
    setShowTimestamps(next)
    try { localStorage.setItem(TIMESTAMPS_KEY, String(next)) } catch { /* storage blocked: lasts until reload */ }
  }

  return (
    <LogViewer
      density="compact"
      fontSize={12}
      height="100%"
      fullScreenButton={false}
      showTimestamps={showTimestamps}
      toolbarEnd={
        <ToggleButton selected={showTimestamps} onChange={toggle}>
          Timestamps
        </ToggleButton>
      }
      className={`m-2 min-h-0 flex-1 [&>div:last-child]:flex-1 ${TOOLBAR} ${MESSAGE}`}
      {...props}
    />
  )
}
