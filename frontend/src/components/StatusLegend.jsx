import { useState } from 'react'
import Button from 'xedonium/Button'
import InfoIcon from 'xedonium/icons/Info'
import { DEFAULT_DOT, DIMMED_STYLE, DOCKER_DOT, StatusPill, StoppedBadge, UpdatingPill, VersionCheckCell } from './ContainerTable'
import Modal from './Modal'

// Sample rows, so the legend renders the very badges the table does.
const row = (update_status, local_digest, latest_tag = '1.0') =>
  ({ tag: '1.0', latest_tag, update_status, local_digest, digest_verified: update_status === 'up_to_date' && !!local_digest })

const Dot = ({ color }) => <span className={`inline-block h-2 w-2 rounded-full ${color}`} />

/** Dot + state badge, dimmed as in the table unless running. */
const State = ({ status }) => (
  <span className="inline-flex items-center gap-2" style={status === 'running' ? undefined : DIMMED_STYLE}>
    <Dot color={DOCKER_DOT[status] ?? DEFAULT_DOT} />
    <StoppedBadge status={status} />
  </span>
)

const SECTIONS = [
  { title: 'Container', items: [
    [<State status="running" />, 'Running (no badge)'],
    [<State status="paused" />, 'Paused: its processes are frozen'],
    [<State status="exited" />, 'Stopped, or its process ended'],
    [<State status="restarting" />, 'Docker is restarting it. If this stays, it is probably crashing: check its logs'],
    [<State status="created" />, 'Created, but never started'],
    [<State status="removing" />, 'Being removed by Docker'],
    [<State status="dead" />, 'Broken: Docker could not fully remove it'],
    [
      <span className="inline-flex items-center gap-2 text-sm font-semibold text-app-text" style={DIMMED_STYLE}>
        <Dot color={DOCKER_DOT.exited} /> Dimmed row
      </span>,
      'The container is not running. It is still scanned, and its actions still work',
    ],
  ] },
  { title: 'Version', items: [
    [<VersionCheckCell container={row('up_to_date', 'sha256:0')} />, 'Tag and image digest match the registry'],
    [<VersionCheckCell container={row('up_to_date', null)} />, 'Tag matches, but the image digest could not be compared'],
    [<VersionCheckCell container={row('update_available', 'sha256:0')} />, 'Same tag, but the image was rebuilt in the registry'],
    [<VersionCheckCell container={row('update_available', 'sha256:0', '2.0')} />, 'A newer tag exists (2.0 is an example)'],
    [<VersionCheckCell container={row('error', null)} />, 'Not known: not scanned, pinned to a digest, or the check failed'],
  ] },
  { title: 'Status', items: [
    [<StatusPill status="up_to_date" />, 'Nothing to update'],
    [<StatusPill status="update_available" />, 'A newer image can be pulled'],
    [<StatusPill status="error" />, 'The check failed. Click the badge in the table to see why'],
    [<StatusPill status="unknown" />, 'Not scanned yet, or pinned to a digest'],
    [<UpdatingPill />, 'Being pulled and recreated now'],
  ] },
]

/** One ⓘ button explaining every color and badge used in the container list. */
export default function StatusLegend() {
  const [open, setOpen] = useState(false)
  const close = () => setOpen(false)

  return (
    <>
      <Button variant="flat" onClick={() => setOpen(true)}
        aria-label="What the colors mean" aria-haspopup="dialog">
        <InfoIcon className="h-4 w-4 shrink-0" />
      </Button>
      {open && (
        <Modal title="What the colors mean" onClose={close} size="lg"
          footer={<Button onClick={close}>Close</Button>}
          ariaLabel="What the colors mean">
          <table className="w-full border-collapse border border-app-border text-left text-[13px]">
            <thead>
              <tr className="border-b border-app-border text-xs uppercase tracking-wider text-app-muted">
                <th scope="col" className="w-40 border-r border-app-border px-4 py-2 text-right font-semibold">Looks like</th>
                <th scope="col" className="px-4 py-2 font-semibold">Meaning</th>
              </tr>
            </thead>
            {SECTIONS.map(s => (
              <tbody key={s.title}>
                <tr className="border-b border-app-border bg-app-bg">
                  <th scope="rowgroup" colSpan={2} className="px-4 py-2 font-semibold text-app-strong">{s.title}</th>
                </tr>
                {s.items.map(([sample, meaning]) => (
                  <tr key={meaning} className="border-b border-app-border">
                    <td className="whitespace-nowrap border-r border-app-border px-4 py-2 text-right align-middle">{sample}</td>
                    <td className="px-4 py-2 align-middle text-app-soft">{meaning}</td>
                  </tr>
                ))}
              </tbody>
            ))}
          </table>
        </Modal>
      )}
    </>
  )
}
