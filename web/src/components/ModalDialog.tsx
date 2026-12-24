import { useEffect, useId, useRef, type ReactNode } from 'react';
import { initAriaInvalidIn } from '../lib/formValidation';

interface ModalDialogProps {
  open: boolean;
  onClose: () => void;
  title: string;
  subtitle?: string;
  wide?: boolean;
  children: ReactNode;
}

/**
 * Native <dialog> modal wrapper adhering to Modern Web Guidance:
 * - Opened via showModal(), dismissed via Esc, visible Close button, or closedby="any"
 * - Safari fallback via pointerdown + pointerup rect check when closedBy is unsupported
 * - NO role="dialog", NO aria-modal, NO manual focus trap, NO html/body scroll locking
 */
export function ModalDialog({
  open,
  onClose,
  title,
  subtitle,
  wide = false,
  children,
}: ModalDialogProps) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) {
      return;
    }
    if (open) {
      if (!dialog.open) {
        dialog.showModal();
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
    }
  }, [open]);

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) {
      return;
    }

    const handleClose = () => {
      dialog.returnValue = '';
      onCloseRef.current();
    };
    dialog.addEventListener('close', handleClose);

    // Safari fallback when <dialog closedby="any"> is not natively supported.
    const needsFallback =
      typeof HTMLDialogElement !== 'undefined' &&
      !('closedBy' in HTMLDialogElement.prototype);
    let pressedOutside = false;

    const isOutside = (e: PointerEvent) => {
      const r = dialog.getBoundingClientRect();
      return (
        e.clientX < r.left ||
        e.clientX > r.right ||
        e.clientY < r.top ||
        e.clientY > r.bottom
      );
    };

    const handlePointerDown = (e: PointerEvent) => {
      pressedOutside = isOutside(e);
    };
    const handlePointerUp = (e: PointerEvent) => {
      if (pressedOutside && isOutside(e) && dialog.open) {
        dialog.close();
      }
      pressedOutside = false;
    };

    if (needsFallback) {
      dialog.addEventListener('pointerdown', handlePointerDown);
      dialog.addEventListener('pointerup', handlePointerUp);
    }

    return () => {
      dialog.removeEventListener('close', handleClose);
      if (needsFallback) {
        dialog.removeEventListener('pointerdown', handlePointerDown);
        dialog.removeEventListener('pointerup', handlePointerUp);
      }
    };
  }, []);

  return (
    <dialog
      ref={dialogRef}
      className={wide ? 'dialog-wide' : undefined}
      aria-labelledby={titleId}
      {...({ closedby: 'any' } as Record<string, string>)}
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
          onClick={() => dialogRef.current?.close()}
        >
          ×
        </button>
      </header>
      <div className="modal-body">{open ? children : null}</div>
    </dialog>
  );
}
