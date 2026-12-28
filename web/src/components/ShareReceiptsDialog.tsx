import { useCallback, useEffect, useId, useRef, useState } from 'react';
import {
  api,
  type ReceiptIntakeTokenCreatedDTO,
  type ReceiptIntakeTokenStatusDTO,
} from '../api/client';
import { formatEventDateTime } from '../lib/dates';
import { ConfirmDialog } from './ConfirmDialog';
import { ModalDialog } from './ModalDialog';

export interface ShareReceiptsDialogProps {
  open: boolean;
  onClose: () => void;
}

async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Fall through to legacy textarea copy.
  }
  const previousFocus =
    document.activeElement instanceof HTMLElement ? document.activeElement : null;
  const host =
    previousFocus?.closest('dialog') ?? document.querySelector('dialog[open]') ?? document.body;
  const field = document.createElement('textarea');
  field.value = text;
  field.setAttribute('readonly', '');
  field.style.cssText = 'position:fixed;inset-block-start:0;opacity:0';
  host.append(field);
  field.select();
  try {
    return document.execCommand('copy');
  } catch {
    return false;
  } finally {
    field.remove();
    previousFocus?.focus({ preventScroll: true });
  }
}

export function ShareReceiptsDialog({ open, onClose }: ShareReceiptsDialogProps) {
  const androidHeadingId = useId();
  const iosHeadingId = useId();
  const urlInputId = useId();
  const tokenInputId = useId();

  const [status, setStatus] = useState<ReceiptIntakeTokenStatusDTO | null>(null);
  const [createdToken, setCreatedToken] = useState<ReceiptIntakeTokenCreatedDTO | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [mutating, setMutating] = useState(false);
  const [confirmAction, setConfirmAction] = useState<'rotate' | 'revoke' | null>(null);
  const [copiedField, setCopiedField] = useState<'url' | 'token' | null>(null);
  const copyTimerRef = useRef<number | null>(null);

  const loadStatus = useCallback(async (signal?: AbortSignal) => {
    setLoading(true);
    setError('');
    try {
      const res = await api.getReceiptIntakeToken(signal);
      if (!signal?.aborted) {
        setStatus(res);
      }
    } catch (err) {
      if (!signal?.aborted) {
        setError(err instanceof Error ? err.message : 'Failed to load receipt intake token.');
      }
    } finally {
      if (!signal?.aborted) {
        setLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    if (!open) {
      setCreatedToken(null);
      setConfirmAction(null);
      setError('');
      setCopiedField(null);
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
        copyTimerRef.current = null;
      }
      return;
    }
    const controller = new AbortController();
    void loadStatus(controller.signal);
    return () => controller.abort();
  }, [open, loadStatus]);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  const handleCopy = async (field: 'url' | 'token', value: string) => {
    const ok = await copyText(value);
    if (!ok) {
      setError('Copy failed — please select and copy the value manually.');
      return;
    }
    setError('');
    setCopiedField(field);
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current);
    }
    copyTimerRef.current = window.setTimeout(() => {
      setCopiedField(null);
      copyTimerRef.current = null;
    }, 2500);
  };

  const handleGenerate = async () => {
    setMutating(true);
    setError('');
    try {
      const res = await api.createReceiptIntakeToken();
      setCreatedToken(res);
      setConfirmAction(null);
      setStatus({
        active: true,
        token_prefix: res.token_prefix,
        created_at: res.created_at,
        intake_url: res.intake_url,
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to generate token.');
    } finally {
      setMutating(false);
    }
  };

  const handleRevoke = async () => {
    setMutating(true);
    setError('');
    try {
      await api.revokeReceiptIntakeToken();
      setCreatedToken(null);
      setConfirmAction(null);
      setStatus((prev) => ({
        active: false,
        intake_url: prev?.intake_url ?? `${window.location.origin}/api/receipt-intake`,
      }));
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to revoke token.');
    } finally {
      setMutating(false);
    }
  };

  const fullIntakeUrl = (() => {
    const raw = status?.intake_url ?? '/api/receipt-intake';
    if (raw.startsWith('http://') || raw.startsWith('https://')) {
      return raw;
    }
    return `${window.location.origin}${raw.startsWith('/') ? raw : `/${raw}`}`;
  })();

  return (
    <>
      <ModalDialog
        open={open}
        onClose={onClose}
        title="Share Receipts"
        subtitle="Send receipt photos or PDFs straight from your phone's Share Sheet."
        wide
      >
        <div className="form-stack connected-apps-dialog">
          {error && (
            <div className="alert alert-danger" role="alert">
              {error}
            </div>
          )}
          <span className="visually-hidden" role="status" aria-live="polite">
            {copiedField ? 'Copied to clipboard.' : ''}
          </span>

          <section className="connected-apps-section" aria-labelledby={androidHeadingId}>
            <div className="connected-apps-section-head">
              <h2 id={androidHeadingId} className="connected-apps-heading">
                Android (PWA Share Sheet)
              </h2>
            </div>
            <p className="hint" style={{ margin: 0 }}>
              Install SplitLedger to your home screen from Chrome. Then tap <strong>Share</strong>{' '}
              on any receipt photo or PDF and pick <strong>SplitLedger</strong> — it opens straight
              into Scan Receipt with no token needed.
            </p>
          </section>

          <section className="connected-apps-section" aria-labelledby={iosHeadingId}>
            <div className="connected-apps-section-head">
              <h2 id={iosHeadingId} className="connected-apps-heading">
                iPhone (Apple Shortcuts)
              </h2>
            </div>

            <div className="field">
              <label htmlFor={urlInputId}>Upload URL (POST multipart/form-data)</label>
              <div className="invite-link-row">
                <input
                  id={urlInputId}
                  type="text"
                  className="input mono"
                  readOnly
                  value={fullIntakeUrl}
                  onFocus={(e) => e.currentTarget.select()}
                />
                <button
                  type="button"
                  className="btn"
                  onClick={() => void handleCopy('url', fullIntakeUrl)}
                >
                  {copiedField === 'url' ? 'Copied!' : 'Copy'}
                </button>
              </div>
            </div>

            {createdToken && (
              <div className="alert alert-warn" role="status">
                <strong>Save this token now — it is shown only once.</strong>
                <div className="invite-link-row" style={{ marginTop: '0.5rem' }}>
                  <input
                    id={tokenInputId}
                    type="text"
                    className="input mono"
                    readOnly
                    aria-label="New receipt intake token"
                    value={createdToken.token}
                    onFocus={(e) => e.currentTarget.select()}
                  />
                  <button
                    type="button"
                    className="btn btn-primary"
                    onClick={() => void handleCopy('token', createdToken.token)}
                  >
                    {copiedField === 'token' ? 'Copied!' : 'Copy Token'}
                  </button>
                </div>
              </div>
            )}

            <div className="form-stack" style={{ gap: '0.5rem' }}>
              {loading ? (
                <p className="hint" style={{ margin: 0 }}>
                  Loading token status…
                </p>
              ) : status?.active ? (
                <div className="receipt-staging-item" style={{ flexWrap: 'wrap', alignItems: 'center' }}>
                  <div className="form-stack" style={{ gap: '0.2rem', minInlineSize: 0, flex: '1 1 14rem' }}>
                    <div className="flex-wrap" style={{ gap: '0.45rem', alignItems: 'center' }}>
                      <span className="badge badge-ok">Active</span>
                      <span className="mono">{status.token_prefix}…</span>
                    </div>
                    <span className="hint">
                      {status.last_used_at
                        ? `Last used ${formatEventDateTime(status.last_used_at)}`
                        : `Created ${status.created_at ? formatEventDateTime(status.created_at) : ''}`}
                    </span>
                  </div>
                  <div className="flex-wrap" style={{ gap: '0.4rem', flexShrink: 0 }}>
                    <button
                      type="button"
                      className="btn btn-sm"
                      disabled={mutating}
                      onClick={() => setConfirmAction('rotate')}
                    >
                      Rotate Token
                    </button>
                    <button
                      type="button"
                      className="btn btn-sm btn-danger"
                      disabled={mutating}
                      onClick={() => setConfirmAction('revoke')}
                    >
                      Revoke
                    </button>
                  </div>
                </div>
              ) : (
                <div className="flex-between">
                  <span className="hint">No active Shortcut token yet.</span>
                  <button
                    type="button"
                    className="btn btn-primary"
                    disabled={mutating}
                    onClick={() => void handleGenerate()}
                  >
                    {mutating ? 'Generating…' : 'Generate Token'}
                  </button>
                </div>
              )}
              <p className="hint" style={{ margin: 0 }}>
                <strong>Write-only security:</strong> This token can only stage uploaded receipts
                for 30 minutes — it cannot read, create, edit, or delete your expenses.
              </p>
            </div>

            <ol className="hint" style={{ margin: 0, paddingInlineStart: '1.25rem', lineHeight: 1.55 }}>
              <li>Create a Shortcut accepting <strong>Images and PDFs</strong> from the Share Sheet.</li>
              <li>
                Add <strong>Get Contents of URL</strong>: method <code>POST</code>, Request Body{' '}
                <code>Form</code> with field <code>files</code> = Shortcut Input, header{' '}
                <code>Authorization: Bearer &lt;token&gt;</code>.
              </li>
              <li>Add <strong>Get Dictionary Value</strong> for key <code>open_url</code>.</li>
              <li>Add <strong>Open URLs</strong> with the Dictionary Value.</li>
            </ol>
          </section>

          <div className="form-actions">
            <button type="button" className="btn btn-primary" onClick={onClose}>
              Done
            </button>
          </div>
        </div>
      </ModalDialog>

      <ConfirmDialog
        open={confirmAction === 'rotate'}
        title="Rotate receipt intake token?"
        description="Your current token will stop working immediately. You'll need to paste the new token into your iPhone Shortcut."
        confirmLabel="Rotate Token"
        busy={mutating}
        onCancel={() => setConfirmAction(null)}
        onConfirm={() => void handleGenerate()}
      />

      <ConfirmDialog
        open={confirmAction === 'revoke'}
        title="Revoke receipt intake token?"
        description="Your iPhone Shortcut will no longer be able to send receipts until you generate a new token."
        confirmLabel="Revoke Token"
        confirmVariant="danger"
        busy={mutating}
        onCancel={() => setConfirmAction(null)}
        onConfirm={() => void handleRevoke()}
      />
    </>
  );
}
