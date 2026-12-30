import { useEffect, useId, useRef, type ReactNode } from 'react';
import { initAriaInvalidIn } from '../../lib/formValidation';
import { DIALOG_STATE_EVENT_NAME } from '../../lib/liveRefresh';

const openDialogStack: HTMLDialogElement[] = [];

function pushOpenDialog(dialog: HTMLDialogElement) {
  const existingIdx = openDialogStack.indexOf(dialog);
  if (existingIdx !== -1) {
    openDialogStack.splice(existingIdx, 1);
  }
  openDialogStack.push(dialog);
}

function removeOpenDialog(dialog: HTMLDialogElement) {
  const existingIdx = openDialogStack.indexOf(dialog);
  if (existingIdx !== -1) {
    openDialogStack.splice(existingIdx, 1);
  }
}

export function getTopOpenDialog(): HTMLDialogElement | null {
  for (let i = openDialogStack.length - 1; i >= 0; i -= 1) {
    const dialog = openDialogStack[i];
    if (dialog && dialog.isConnected && dialog.open) {
      return dialog;
    }
    openDialogStack.splice(i, 1);
  }
  if (typeof document !== 'undefined') {
    const openDialogs = document.querySelectorAll<HTMLDialogElement>('dialog[open]');
    return openDialogs[openDialogs.length - 1] ?? null;
  }
  return null;
}

function notifyDialogStateChange() {
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new CustomEvent(DIALOG_STATE_EVENT_NAME));
  }
}

export function registerOpenDialog(dialog: HTMLDialogElement): void {
  pushOpenDialog(dialog);
  notifyDialogStateChange();
}

export function unregisterOpenDialog(dialog: HTMLDialogElement): void {
  const wasTracked = openDialogStack.includes(dialog);
  removeOpenDialog(dialog);
  if (wasTracked) {
    notifyDialogStateChange();
  }
}

interface ModalDialogProps {
  open: boolean;
  onClose: () => void;
  /** Optional guard for dirty forms: sets closedby="closerequest", intercepts Esc/Close/outside clicks. */
  dirty?: boolean;
  /** Disables the header × button and ignores Esc/backdrop/close requests (e.g. while an action is in-flight). */
  disableClose?: boolean;
  onCloseRequest?: () => void;
  title: string;
  subtitle?: string;
  wide?: boolean;
  xl?: boolean;
  children: ReactNode;
}

/**
 * Native <dialog> modal wrapper adhering to Modern Web Guidance:
 * - Opened via showModal(), dismissed via Esc, visible Close button, or closedby="any"
 * - Dirty forms opt into closedby="closerequest" + cancel interception via onCloseRequest
 * - In-flight actions can opt into disableClose to disable the × button and ignore dismissal
 * - Safari fallback via pointerdown + pointerup rect check when closedBy is unsupported
 * - NO role="dialog", NO aria-modal, NO manual focus trap, NO html/body scroll locking
 */
export function ModalDialog({
  open,
  onClose,
  dirty = false,
  disableClose = false,
  onCloseRequest,
  title,
  subtitle,
  wide = false,
  xl = false,
  children,
}: ModalDialogProps) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;
  const dirtyRef = useRef(dirty);
  dirtyRef.current = dirty;
  const disableCloseRef = useRef(disableClose);
  disableCloseRef.current = disableClose;
  const onCloseRequestRef = useRef(onCloseRequest);
  onCloseRequestRef.current = onCloseRequest;

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) {
      return;
    }
    if (open) {
      if (!dialog.open) {
        dialog.showModal();
        pushOpenDialog(dialog);
        notifyDialogStateChange();
      }
      initAriaInvalidIn(dialog);
      const frame = window.requestAnimationFrame(() => {
        if (!dialog.open) {
          return;
        }
        const target =
          dialog.querySelector<HTMLElement>('[data-initial-focus]') ??
          dialog.querySelector<HTMLElement>(
            '.modal-body input:not([disabled]):not([type="hidden"]), .modal-body select:not([disabled]), .modal-body textarea:not([disabled])',
          );
        target?.focus();
      });
      return () => window.cancelAnimationFrame(frame);
    } else if (dialog.open) {
      dialog.close();
      removeOpenDialog(dialog);
      notifyDialogStateChange();
    }
  }, [open]);

  useEffect(() => {
    const dialog = dialogRef.current;
    return () => {
      if (dialog) {
        removeOpenDialog(dialog);
        if (dialog.open) {
          dialog.close();
          notifyDialogStateChange();
        }
      }
    };
  }, []);

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) {
      return;
    }

    const handleClose = () => {
      // Chromium queues the native `close` event asynchronously after close().
      // If the dialog was reopened via showModal() before that task ran, ignore it.
      if (dialog.open) {
        return;
      }
      dialog.returnValue = '';
      removeOpenDialog(dialog);
      notifyDialogStateChange();
      onCloseRef.current();
    };
    const handleCancel = (e: Event) => {
      if (disableCloseRef.current) {
        e.preventDefault();
        return;
      }
      if (dirtyRef.current && onCloseRequestRef.current) {
        e.preventDefault();
        onCloseRequestRef.current();
      }
    };
    dialog.addEventListener('close', handleClose);
    dialog.addEventListener('cancel', handleCancel);

    // Safari fallback when <dialog closedby> is not natively supported.
    const needsFallback =
      typeof HTMLDialogElement !== 'undefined' && !('closedBy' in HTMLDialogElement.prototype);
    let pressedOutside = false;

    const isOutside = (e: MouseEvent) => {
      const r = dialog.getBoundingClientRect();
      return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
    };

    const handlePointerDown = (e: PointerEvent) => {
      if (e.button !== 0 || e.target !== dialog) {
        pressedOutside = false;
        return;
      }
      pressedOutside = isOutside(e);
    };
    const handlePointerUp = (e: PointerEvent) => {
      if (e.target !== dialog || !isOutside(e)) {
        pressedOutside = false;
      }
    };
    const handlePointerCancel = () => {
      pressedOutside = false;
    };
    const handleClick = (e: MouseEvent) => {
      if (e.target !== dialog) {
        pressedOutside = false;
        return;
      }
      if (pressedOutside && isOutside(e) && dialog.open) {
        pressedOutside = false;
        if (disableCloseRef.current) {
          return;
        }
        if (dirtyRef.current && onCloseRequestRef.current) {
          onCloseRequestRef.current();
        } else if (needsFallback && !dirtyRef.current) {
          dialog.close();
        }
        return;
      }
      pressedOutside = false;
    };

    // Always listen for outside clicks so dirty closedby="closerequest" dialogs
    // can route backdrop clicks to onCloseRequest (browsers suppress close/cancel).
    // Deferring onCloseRequest to `click` prevents a newly opened ConfirmDialog
    // from being immediately light-dismissed by the trailing mouseup/click.
    dialog.addEventListener('pointerdown', handlePointerDown);
    dialog.addEventListener('pointerup', handlePointerUp);
    dialog.addEventListener('pointercancel', handlePointerCancel);
    dialog.addEventListener('click', handleClick);

    return () => {
      dialog.removeEventListener('close', handleClose);
      dialog.removeEventListener('cancel', handleCancel);
      dialog.removeEventListener('pointerdown', handlePointerDown);
      dialog.removeEventListener('pointerup', handlePointerUp);
      dialog.removeEventListener('pointercancel', handlePointerCancel);
      dialog.removeEventListener('click', handleClick);
    };
  }, []);

  const handleCloseClick = () => {
    if (disableCloseRef.current) {
      return;
    }
    if (dirtyRef.current && onCloseRequestRef.current) {
      onCloseRequestRef.current();
      return;
    }
    dialogRef.current?.close();
  };

  return (
    <dialog
      ref={dialogRef}
      className={xl ? 'dialog-xl' : wide ? 'dialog-wide' : undefined}
      aria-labelledby={titleId}
      {...({ closedby: disableClose ? 'none' : dirty ? 'closerequest' : 'any' } as Record<
        string,
        string
      >)}
    >
      <header className="modal-header">
        <div>
          <h1 id={titleId} className="modal-title">
            {title}
          </h1>
          {subtitle && <p className="modal-subtitle">{subtitle}</p>}
        </div>
        <button
          type="button"
          className="modal-close"
          aria-label="Close"
          disabled={disableClose}
          onClick={handleCloseClick}
        >
          ×
        </button>
      </header>
      <div className="modal-body">{open ? children : null}</div>
    </dialog>
  );
}
