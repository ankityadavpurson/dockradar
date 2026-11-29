import Alert from 'xedonium/Alert'
import Button from 'xedonium/Button'
import HelperText from 'xedonium/HelperText'
import LockIcon from 'xedonium/icons/Lock'
import Flex from 'xedonium/Flex'
import TextLink from 'xedonium/TextLink'
import { registryHostOf } from '../api/client'
import Modal from './Modal'

const AUTH_ERROR = /authenticat|credential|private/i

/** True when a scan error means the registry wants a sign-in. */
export const isAuthError = (message) => AUTH_ERROR.test(message || '')

/**
 * Shows why a scan couldn't determine a container's update status. Opened by
 * clicking the red "Error" status pill in the container list. For sign-in
 * errors it offers to add credentials for the image's registry.
 */
export default function ErrorDetailDialog({ container, onClose, onAddCredentials }) {
  const host = registryHostOf(container.repository)
  const authError = isAuthError(container.error_message)
  const addCredentials = onAddCredentials && (() => onAddCredentials(host, container.repository))
  const registriesLink = addCredentials
    ? (
      <TextLink href="#/settings" onClick={e => { e.preventDefault(); addCredentials() }}>
        Settings → Registries
      </TextLink>
    )
    : 'Settings → Registries'

  const title = (
    <span className="block min-w-0 normal-case tracking-normal">
      <span className="block truncate">Scan error - {container.name}</span>
      <span className="block truncate font-mono text-xs font-normal text-app-muted">
        {container.repository}:{container.tag}
      </span>
    </span>
  )

  return (
    <Modal title={title} onClose={onClose} size="md"
      footer={
        <Flex align="center" justify="end" wrap gap={2}>
          {authError && addCredentials && (
            <Button variant="secondary" onClick={addCredentials}>
              <LockIcon className="h-4 w-4 shrink-0" /> Add credentials for {host}
            </Button>
          )}
          <Button onClick={onClose}>Close</Button>
        </Flex>
      }
      ariaLabel={`Scan error for ${container.name}`}>
      <Alert tone="danger">
        <span className="break-words">
          {container.error_message
            || 'The last scan could not determine this container’s update status.'}
        </span>
      </Alert>

      <HelperText className="!text-[13px] leading-relaxed">
        {authError ? (
          <>
            This image looks private. Add a username and access token for{' '}
            <span className="font-mono">{host}</span> in {registriesLink}, then run
            a scan again. The same credentials are used to pull the image when you update it.
          </>
        ) : (
          <>
            DockRadar couldn’t check this image against its registry, so its update
            status is unknown. Common causes: the image is private (it needs
            credentials - add them in {registriesLink}), the repository was renamed or
            removed, or the registry was unreachable. Fix access and run a scan again.
          </>
        )}
      </HelperText>
    </Modal>
  )
}
