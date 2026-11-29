import ActionMenu from 'xedonium/ActionMenu'
import MoreVerticalIcon from 'xedonium/icons/MoreVertical'

/** Per-row ⋮ actions menu (xedonium ActionMenu: portalled, flips near viewport edges). */
const RowMenu = ({ container: c, hasCompose, isBusy, isScanning, onConfirmUpdate, onComposeUpdate, onConfirmDelete, onShowDetails, onScan }) => {
  const outdated = c.update_status === 'update_available'

  const items = [
    { key: 'details', label: 'View details', onClick: () => onShowDetails && onShowDetails(c) },
    onScan && {
      key: 'scan',
      label: isScanning ? 'Scanning…' : 'Scan image',
      disabled: isBusy || isScanning,
      onClick: () => onScan(c),
    },
    hasCompose && { key: 'compose', label: 'Update via compose', onClick: () => onComposeUpdate && onComposeUpdate(c) },
    {
      key: 'update',
      label: outdated ? 'Update (pull + recreate)' : 'Re-pull & recreate',
      onClick: () => onConfirmUpdate(c),
    },
    { key: 'remove', label: 'Remove container', tone: 'danger', hasDialog: true, onClick: () => onConfirmDelete(c) },
  ].filter(Boolean).map(i => ({ ...i, disabled: i.disabled ?? isBusy }))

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
