import ActionMenu from 'xedonium/ActionMenu'
import MoreVerticalIcon from 'xedonium/icons/MoreVertical'

/** Per-row ⋮ actions menu (xedonium ActionMenu: portalled, flips near viewport edges). */
const RowMenu = ({ container: c, hasCompose, composeService, composeUnavailable, isBusy, isScanning, onConfirmUpdate, onComposeUpdate, onConfirmDelete, onShowDetails, onScan }) => {
  const outdated = c.update_status === 'update_available'
  // An offline host's agent can't act; only the details stay available.
  const offline = c.host_online === false

  const items = [
    { key: 'details', label: 'View details', onClick: () => onShowDetails && onShowDetails(c) },
    onScan && {
      key: 'scan',
      label: isScanning ? 'Scanning…' : 'Scan image',
      disabled: isBusy || isScanning,
      onClick: () => onScan(c),
    },
    hasCompose && {
      key: 'compose',
      label: 'Update via compose',
      description: composeUnavailable
        ? 'Compose CLI not available in this deployment'
        : composeService && `Service: ${composeService}`,
      disabled: isBusy || composeUnavailable,
      onClick: () => onComposeUpdate && onComposeUpdate(c),
    },
    {
      key: 'update',
      label: outdated ? 'Update (pull + recreate)' : 'Re-pull & recreate',
      onClick: () => onConfirmUpdate(c),
    },
    { key: 'remove', label: 'Remove container', tone: 'danger', hasDialog: true, onClick: () => onConfirmDelete(c) },
  ].filter(Boolean).map(i => ({ ...i, disabled: (i.disabled ?? isBusy) || (offline && i.key !== 'details') }))

  return (
    <ActionMenu
      label={`Actions for ${c.name}`}
      trigger={<MoreVerticalIcon className="h-4 w-4 shrink-0" />}
      variant="flat"
      placement="bottom-end"
      items={items}
    />
  )
}

export default RowMenu
