import ActionMenu from 'xedonium/ActionMenu'
import MoreVerticalIcon from 'xedonium/icons/MoreVertical'

/** Auto-update modes a container can be set to (see the hub's /auto-update route). */
export const AUTO_UPDATE_LABELS = {
  off:     'Off',
  pull:    'Pull + recreate',
  compose: 'Via compose',
}

const RowMenu = ({ container: c, hasCompose, composeService, composeUnavailable, isBusy, isScanning, onConfirmUpdate, onComposeUpdate, onConfirmDelete, onShowDetails, onShowLogs, onScan, onToggleAutoUpdate }) => {
  const outdated = c.update_status === 'update_available'
  // An offline host's agent can't act; only the details stay available.
  const offline = c.host_online === false
  const auto = c.auto_update || 'off'
  // A digest-pinned image has no newer version to move to.
  const pinned = c.tag?.startsWith('sha256:')

  const autoItem = onToggleAutoUpdate && {
    key: 'auto',
    label: auto === 'off' ? 'Enable auto-update' : 'Disable auto-update',
    description: auto === 'off'
      ? (pinned ? 'Pinned to a digest - nothing newer to pull' : 'Update by itself after each scan')
      : `On - ${AUTO_UPDATE_LABELS[auto] ?? auto}`,
    hasDialog: true,
    // Changing the setting doesn't touch the container, so it stays allowed
    // while a scan or update runs.
    disabled: offline || (auto === 'off' && pinned),
    onClick: () => onToggleAutoUpdate(c),
  }

  const items = [
    { key: 'details', label: 'View details', onClick: () => onShowDetails && onShowDetails(c) },
    onShowLogs && {
      key: 'logs',
      label: 'View live log',
      disabled: offline,
      onClick: () => onShowLogs(c),
    },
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

  // Auto-update sits above the destructive Remove item.
  if (autoItem) items.splice(items.length - 1, 0, autoItem)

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
