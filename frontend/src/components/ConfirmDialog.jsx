import XConfirmDialog from 'xedonium/ConfirmDialog'
import BodyText from 'xedonium/BodyText'

export default function ConfirmDialog({
  open, title, message, onConfirm, onCancel,
  confirmLabel = 'Confirm', danger = false, children,
}) {
  return (
    <XConfirmDialog
      open={!!open}
      title={title}
      tone={danger ? 'danger' : 'default'}
      confirmLabel={confirmLabel}
      onConfirm={onConfirm}
      onClose={onCancel}
    >
      <BodyText className="whitespace-pre-line">{message}</BodyText>
      {children}
    </XConfirmDialog>
  )
}
