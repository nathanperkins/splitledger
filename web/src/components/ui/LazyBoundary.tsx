import {
  Component,
  lazy,
  Suspense,
  useEffect,
  useId,
  useRef,
  type ComponentType,
  type LazyExoticComponent,
  type ReactNode,
} from 'react';
import { registerOpenDialog, unregisterOpenDialog } from './ModalDialog';

// oxlint-disable-next-line typescript/no-explicit-any -- matches React.lazy's own constraint
export interface LazyModule<T extends ComponentType<any>> {
  Component: T;
  prefetch: () => void;
  reset: () => void;
}

/**
 * Wraps React.lazy with explicit reset (so ErrorBoundary "Try again" retries a
 * fresh import() instead of re-throwing React's cached rejected promise) and
 * an optional fire-and-forget prefetch helper for offline-critical chunks.
 */
// oxlint-disable-next-line typescript/no-explicit-any -- matches React.lazy's own constraint
export function createLazyModule<T extends ComponentType<any>>(
  loader: () => Promise<{ default: T }>,
): LazyModule<T> {
  let inner: LazyExoticComponent<T> | null = null;
  const ensure = (): LazyExoticComponent<T> => {
    if (inner === null) {
      const next = lazy(loader);
      inner = next;
      return next;
    }
    return inner;
  };
  const Component = ((props: Record<string, unknown>) => {
    const Target = ensure() as unknown as ComponentType<Record<string, unknown>>;
    return <Target {...props} />;
  }) as unknown as T;
  return {
    Component,
    prefetch: () => {
      void loader().catch(() => {
        // Ignore idle prefetch failures; real opens go through LazyBoundary.
      });
    },
    reset: () => {
      inner = null;
    },
  };
}

function isLikelyOfflineError(): boolean {
  return typeof navigator !== 'undefined' && navigator.onLine === false;
}

function ChunkLoadingCard({ label }: { label: string }) {
  return (
    <div className="card" role="status" aria-live="polite">
      <p className="muted" style={{ margin: 0 }}>
        {label}
      </p>
    </div>
  );
}

function ChunkErrorContent({
  label,
  onRetry,
  onClose,
  closeLabel = 'Close',
}: {
  label: string;
  onRetry: () => void;
  onClose?: () => void;
  closeLabel?: string;
}) {
  const message = isLikelyOfflineError()
    ? `Couldn’t load ${label} while offline. Reconnect and try again.`
    : `Couldn’t load ${label}. This can happen after an app update or connection drop.`;

  return (
    <div className="stack-sm">
      <div className="alert alert-danger" role="alert">
        {message}
      </div>
      <div className="flex-wrap" style={{ gap: '0.5rem' }}>
        <button type="button" className="btn btn-primary btn-sm" onClick={onRetry}>
          Try again
        </button>
        <button
          type="button"
          className="btn btn-sm"
          onClick={() => {
            if (typeof window !== 'undefined') {
              window.location.reload();
            }
          }}
        >
          Reload page
        </button>
        {onClose && (
          <button type="button" className="btn btn-ghost btn-sm" onClick={onClose}>
            {closeLabel}
          </button>
        )}
      </div>
    </div>
  );
}

/**
 * Lightweight native <dialog> shell used only during lazy dialog loading/error.
 * Intentionally avoids ModalDialog's async `close` event listener so unmounting
 * the fallback when the real dialog chunk finishes loading can never invoke
 * `onClose` and accidentally dismiss the newly opened dialog.
 */
function DialogChunkShell({
  title,
  onClose,
  children,
}: {
  title: string;
  onClose: () => void;
  children: ReactNode;
}) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) {
      return;
    }
    if (!dialog.open) {
      dialog.showModal();
      registerOpenDialog(dialog);
    }
    const handleCancel = (e: Event) => {
      e.preventDefault();
      onCloseRef.current();
    };
    dialog.addEventListener('cancel', handleCancel);
    return () => {
      dialog.removeEventListener('cancel', handleCancel);
      if (dialog.open) {
        dialog.close();
      }
      unregisterOpenDialog(dialog);
    };
  }, []);

  return (
    <dialog ref={dialogRef} aria-labelledby={titleId}>
      <header className="modal-header">
        <div>
          <h1 id={titleId} className="modal-title">
            {title}
          </h1>
        </div>
        <button
          type="button"
          className="modal-close"
          aria-label="Close"
          onClick={() => onCloseRef.current()}
        >
          ×
        </button>
      </header>
      <div className="modal-body">{children}</div>
    </dialog>
  );
}

interface LazyBoundaryProps {
  loadingLabel: string;
  errorLabel: string;
  onReset: () => void;
  dialogTitle?: string;
  onCloseDialog?: () => void;
  onBack?: () => void;
  backLabel?: string;
  children: ReactNode;
}

interface LazyBoundaryState {
  hasError: boolean;
}

/**
 * Suspense + ErrorBoundary wrapper for lazily loaded views and dialogs.
 * Resets the underlying lazy module both on Retry and on unmount-after-error so
 * revisiting a view or reopening a dialog after going back online refetches it.
 */
export class LazyBoundary extends Component<LazyBoundaryProps, LazyBoundaryState> {
  override state: LazyBoundaryState = { hasError: false };

  static getDerivedStateFromError(): LazyBoundaryState {
    return { hasError: true };
  }

  override componentWillUnmount(): void {
    if (this.state.hasError) {
      this.props.onReset();
    }
  }

  private handleRetry = (): void => {
    this.props.onReset();
    this.setState({ hasError: false });
  };

  override render(): ReactNode {
    const {
      loadingLabel,
      errorLabel,
      dialogTitle,
      onCloseDialog,
      onBack,
      backLabel = 'Go back',
      children,
    } = this.props;

    if (this.state.hasError) {
      if (dialogTitle && onCloseDialog) {
        return (
          <DialogChunkShell title={dialogTitle} onClose={onCloseDialog}>
            <ChunkErrorContent
              label={errorLabel}
              onRetry={this.handleRetry}
              onClose={onCloseDialog}
            />
          </DialogChunkShell>
        );
      }
      return (
        <div className="card">
          <ChunkErrorContent
            label={errorLabel}
            onRetry={this.handleRetry}
            onClose={onBack}
            closeLabel={backLabel}
          />
        </div>
      );
    }

    const fallback =
      dialogTitle && onCloseDialog ? (
        <DialogChunkShell title={dialogTitle} onClose={onCloseDialog}>
          <p className="muted" role="status" aria-live="polite" style={{ margin: 0 }}>
            {loadingLabel}
          </p>
        </DialogChunkShell>
      ) : (
        <ChunkLoadingCard label={loadingLabel} />
      );

    return <Suspense fallback={fallback}>{children}</Suspense>;
  }
}
