import { useEffect, useState } from 'react'
import Alert from 'xedonium/Alert'
import Checkbox from 'xedonium/Checkbox'
import { registriesApi, registryHostOf } from '../api/client'
import ConfirmDialog from './ConfirmDialog'

/**
 * "Remove container?" confirmation. When DockRadar has saved credentials for
 * the container's registry and no other container uses that registry, they
 * are removed too (the user can opt out) - with a warning, since images from
 * that registry can no longer be checked or pulled afterwards.
 */
export default function RemoveContainerDialog({ container, containers, onConfirm, onCancel }) {
  const [registries, setRegistries] = useState(null)
  const [removeCreds, setRemoveCreds] = useState(false)

  useEffect(() => {
    if (!container) return
    setRegistries(null)
    setRemoveCreds(false)
    registriesApi.list().then(r => setRegistries(r.registries)).catch(() => setRegistries([]))
  }, [container])

  const host = container ? registryHostOf(container.repository) : null
  const saved = registries?.find(r => r.host === host)
  const othersOnHost = saved
    ? containers.filter(c => c.name !== container.name && registryHostOf(c.repository) === host)
    : []
  const credsWillGo = !!saved && othersOnHost.length === 0

  return (
    <ConfirmDialog
      open={!!container}
      title={`Remove ${container?.name}?`}
      message="This will stop and permanently remove the container. This action cannot be undone."
      confirmLabel="Remove"
      danger
      onConfirm={() => onConfirm(container, credsWillGo && removeCreds ? host : null)}
      onCancel={onCancel}
    >
      {credsWillGo && (
        <Alert tone={removeCreds ? 'warning' : 'info'} className="mt-3" title="Registry credentials">
          <div className="space-y-2">
            <p className="break-words">
              No other container uses <span className="font-mono">{host}</span>. You can also
              remove the saved credentials for it (signed in
              as <span className="font-mono">{saved.username}</span>).
            </p>
            <Checkbox checked={removeCreds} onChange={setRemoveCreds}
              label={`Also remove the credentials for ${host}`} />
            {removeCreds && (
              <p className="break-words">
                Images from {host} won’t be checked or pulled with them anymore - you’d have
                to add them again in Settings → Registries.
              </p>
            )}
          </div>
        </Alert>
      )}
      {saved && othersOnHost.length > 0 && (
        <p className="mt-3 text-sm text-app-muted break-words">
          The saved credentials for <span className="font-mono">{host}</span> are kept - still used
          by {othersOnHost.map(c => c.name).join(', ')}.
        </p>
      )}
    </ConfirmDialog>
  )
}
