import { useEffect, useState } from 'react'
import Alert from 'xedonium/Alert'
import Button from 'xedonium/Button'
import LinkIcon from 'xedonium/icons/Link'
import RadioGroup from 'xedonium/RadioGroup'
import Stack from 'xedonium/Stack'
import HelperText from 'xedonium/HelperText'
import ConfirmDialog from './ConfirmDialog'
import { AUTO_UPDATE_LABELS } from './RowMenu'
import { describeComposeSource } from '../api/client'

/** Label of a mode choice with a line of explanation under it. */
const choice = (title, hint) => (
  <Stack as="span" gap={0}>
    <span>{title}</span>
    {hint && <HelperText as="span">{hint}</HelperText>}
  </Stack>
)

/**
 * Turns a container's auto-update on or off. When it is off, asks how new
 * images should be applied: pull + recreate, or compose - which needs a
 * usable compose file (its own, or a linked stack); without one the compose
 * choice is disabled and onLinkCompose offers to link one. When it is on,
 * asks to confirm turning it off.
 * onConfirm receives the new mode: 'pull' | 'compose' | 'off'.
 */
export default function AutoUpdateDialog({
  container: c, hasCompose = false, composeService, composeUnavailable = false, onConfirm, onCancel, onLinkCompose,
}) {
  const enabled = !!c && c.auto_update && c.auto_update !== 'off'
  const composeOk = hasCompose && !composeUnavailable
  const [mode, setMode] = useState('pull')

  // Each time the dialog opens, preselect compose for compose-managed containers.
  useEffect(() => {
    if (c) setMode(composeOk ? 'compose' : 'pull')
  }, [c, composeOk])

  if (enabled) {
    return (
      <ConfirmDialog
        open
        title={`Disable auto-update for ${c.name}?`}
        message={`${c.name} is updated automatically (${(AUTO_UPDATE_LABELS[c.auto_update] ?? c.auto_update).toLowerCase()}) after each scan that finds a new image.
Once disabled, new images are only reported - you update it yourself.`}
        confirmLabel="Disable"
        danger
        onConfirm={() => onConfirm(c, 'off')}
        onCancel={onCancel}
      />
    )
  }

  // Where a compose update would get its file from, or why it has none.
  const src = c?.compose_source
  const composeHint = composeUnavailable
    ? 'Compose CLI not available in this deployment.'
    : hasCompose
      ? `docker compose pull + up -d${composeService ? ` for service ${composeService}` : ''}, using ${describeComposeSource(src) || 'its compose file'}.`
      : src && src.status !== 'none'
        ? `Not available: ${describeComposeSource(src)}.`
        : 'Not available: no compose file is linked to this container.'
  const options = [
    { value: 'pull', label: choice(AUTO_UPDATE_LABELS.pull,
      'Pull the new image and recreate the container with its current configuration.') },
    { value: 'compose', disabled: !composeOk, label: choice(AUTO_UPDATE_LABELS.compose, composeHint) },
  ]

  return (
    <ConfirmDialog
      open={!!c}
      title={`Enable auto-update for ${c?.name}?`}
      message="After each scan that finds a new image, DockRadar updates this container by itself. Choose how:"
      confirmLabel="Enable"
      onConfirm={() => onConfirm(c, mode)}
      onCancel={onCancel}
    >
      <Stack gap={2} className="mt-3">
        <RadioGroup name="auto-update-mode" value={mode} onChange={setMode} options={options} />
        {!hasCompose && !composeUnavailable && onLinkCompose && (
          <Alert tone="info">
            <Stack gap={2} align="start">
              <span>Link a compose file to update it through its compose project.</span>
              <Button variant="secondary" onClick={() => onLinkCompose(c)}>
                <LinkIcon className="h-3.5 w-3.5 shrink-0" />Link a compose file
              </Button>
            </Stack>
          </Alert>
        )}
      </Stack>
    </ConfirmDialog>
  )
}
