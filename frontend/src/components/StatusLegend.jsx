import { useState } from 'react'
import Button from 'xedonium/Button'
import InfoIcon from 'xedonium/icons/Info'
import { DEFAULT_DOT, DIMMED_STYLE, DOCKER_DOT, StatusPill, StoppedBadge, UpdatingPill, VersionCheckCell } from './ContainerTable'
import Modal from './Modal'
import BodyText from 'xedonium/BodyText'
import Flex from 'xedonium/Flex'
import Table from 'xedonium/Table'
import StatusDot from './StatusDot'

// Sample rows, so the legend renders the very badges the table does.
const row = (update_status, local_digest, latest_tag = '1.0') =>
  ({ tag: '1.0', latest_tag, update_status, local_digest, digest_verified: update_status === 'up_to_date' && !!local_digest })

/** Dot + state badge, dimmed as in the table unless running. */
const State = ({ status }) => (
  <Flex as="span" inline align="center" gap={2} style={status === 'running' ? undefined : DIMMED_STYLE}>
    <StoppedBadge status={status} />
    <StatusDot color={DOCKER_DOT[status] ?? DEFAULT_DOT} />
  </Flex>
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
      <Flex as="span" inline align="center" gap={2} className="font-semibold" style={DIMMED_STYLE}>
        Dimmed row <StatusDot color={DOCKER_DOT.exited} />
      </Flex>,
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
      <Button variant="flat" onClick={() => setOpen(true)} className="h-7 w-7 !p-0"
        aria-label="What the colors mean" aria-haspopup="dialog">
        <InfoIcon className="h-4 w-4 shrink-0" />
      </Button>
      {open && (
        <Modal title="What the colors mean" onClose={close} size="lg"
          footer={<Button onClick={close}>Close</Button>}
          ariaLabel="What the colors mean">
          {SECTIONS.map(s => (
            <Table key={s.title} compact rowKey="meaning" caption={s.title}
              columns={[
                // Fixed-width samples, so the columns line up across the tables.
                { key: 'sample', header: s.title, align: 'right',
                  render: r => <Flex justify="end" className="w-32">{r.sample}</Flex> },
                { key: 'meaning', header: 'Meaning',
                  render: r => <BodyText as="span" className="!text-[13px] !text-app-soft">{r.meaning}</BodyText> },
              ]}
              rows={s.items.map(([sample, meaning]) => ({ sample, meaning }))}
              className="shrink-0 [&_td:last-child]:w-full" />
          ))}
        </Modal>
      )}
    </>
  )
}
