import type { ReactNode } from 'react';
import { ModalDialog } from './ModalDialog';

export interface ConfirmDialogProps {
  open: boolean;
  title: string;
  subtitle?: string;
  description: ReactNode;
  confirmLabel?: string;
  confirmVariant?: 'danger' | 'primary';
  cancelLabel?: string;
  busy?: boolean;
  busyLabel?: string;
  confirmDisabled?: boolean;
  confirmDisabledTitle?: string;
  secondaryLabel?: string;
  onSecondary?: () => void;
  error?: string | null;
  onConfirm: () => void | Promise<void>;
  onCancel: () => void;
}

export function ConfirmDialog({
  open,
  title,
  subtitle,
  description,
  confirmLabel = 'Confirm',
  confirmVariant = 'danger',
  cancelLabel = 'Cancel',
  busy = false,
  busyLabel,
  confirmDisabled = false,
  confirmDisabledTitle,
  secondaryLabel,
  onSecondary,
  error = null,
  onConfirm,
  onCancel,
}: ConfirmDialogProps) {
  const handleCancel = () => {
    if (!busy) {
      onCancel();
    }
  };

  return (
    <ModalDialog
      open={open}
      onClose={handleCancel}
      disableClose={busy}
      title={title}
      subtitle={subtitle}
    >
      <div className="form-stack">
        <div
          className="confirm-dialog-description"
          style={{ margin: 0, fontSize: '0.9rem', lineHeight: 1.5 }}
        >
          {description}
        </div>
        {error && (
          <div className="alert alert-danger" role="alert">
            {error}
          </div>
        )}
        <div className="form-actions">
          <button
            type="button"
            className="btn"
            data-initial-focus="true"
            disabled={busy}
            onClick={handleCancel}
          >
            {cancelLabel}
          </button>
          {secondaryLabel && onSecondary && (
            <button type="button" className="btn" disabled={busy} onClick={onSecondary}>
              {secondaryLabel}
            </button>
          )}
          <button
            type="button"
            className={`btn ${confirmVariant === 'primary' ? 'btn-primary' : 'btn-danger'}`}
            disabled={busy || confirmDisabled}
            title={confirmDisabled ? confirmDisabledTitle : undefined}
            onClick={() => void onConfirm()}
          >
            {busy ? (busyLabel ?? 'Working…') : confirmLabel}
          </button>
        </div>
      </div>
    </ModalDialog>
  );
}

export interface DiscardChangesDialogProps {
  open: boolean;
  onKeepEditing: () => void;
  onDiscard: () => void;
}

export function DiscardChangesDialog({
  open,
  onKeepEditing,
  onDiscard,
}: DiscardChangesDialogProps) {
  return (
    <ConfirmDialog
      open={open}
      title="Discard unsaved changes?"
      description="You have unsaved changes. Are you sure you want to discard them?"
      cancelLabel="Keep editing"
      confirmLabel="Discard changes"
      confirmVariant="danger"
      onCancel={onKeepEditing}
      onConfirm={onDiscard}
    />
  );
}
