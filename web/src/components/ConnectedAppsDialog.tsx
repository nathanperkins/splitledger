import { useCallback, useEffect, useId, useRef, useState } from 'react';
import { api, type OAuthAppDTO } from '../api/client';
import { formatEventDateWithYear } from '../lib/dates';
import { ConfirmDialog } from './ConfirmDialog';
import { ModalDialog } from './ModalDialog';

let lastCopyAnnouncement = '';

function legacyCopy(text: string): boolean {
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

function hasWriteScope(scope: string): boolean {
  return scope
    .trim()
    .split(/\s+/)
    .includes('ledger:write');
}

export interface ConnectedAppsDialogProps {
  open: boolean;
  onClose: () => void;
  mcpUrl: string;
}

export function ConnectedAppsDialog({
  open,
  onClose,
  mcpUrl,
}: ConnectedAppsDialogProps) {
  const connectHeadingId = useId();
  const activeHeadingId = useId();
  const mcpUrlInputId = useId();
  const urlInputRef = useRef<HTMLInputElement>(null);

  const [apps, setApps] = useState<OAuthAppDTO[]>([]);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [copyState, setCopyState] = useState<'idle' | 'copied' | 'failed'>('idle');
  const [announcement, setAnnouncement] = useState('');
  const [revokeTarget, setRevokeTarget] = useState<OAuthAppDTO | null>(null);
  const [revoking, setRevoking] = useState(false);
  const [revokeError, setRevokeError] = useState<string | null>(null);

  const copyTimerRef = useRef<number | null>(null);
  const copyRafRef = useRef<number | null>(null);
  const mountedRef = useRef(true);
  const loadSeqRef = useRef(0);
  const revokeSeqRef = useRef(0);
  const activeAbortRef = useRef<AbortController | null>(null);

  const clearCopyTimers = useCallback(() => {
    if (copyTimerRef.current !== null) {
      window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = null;
    }
    if (copyRafRef.current !== null) {
      window.cancelAnimationFrame(copyRafRef.current);
      copyRafRef.current = null;
    }
  }, []);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      activeAbortRef.current?.abort();
      clearCopyTimers();
    };
  }, [clearCopyTimers]);

  const fetchApps = useCallback(async () => {
    activeAbortRef.current?.abort();
    const controller = new AbortController();
    activeAbortRef.current = controller;
    const seq = ++loadSeqRef.current;
    setLoading(true);
    setLoadError('');
    try {
      const res = await api.listOAuthApps(controller.signal);
      if (mountedRef.current && seq === loadSeqRef.current) {
        setApps(res.apps);
      }
    } catch (err) {
      if (controller.signal.aborted) {
        return;
      }
      if (mountedRef.current && seq === loadSeqRef.current) {
        setApps([]);
        setLoadError(
          err instanceof Error ? err.message : 'Failed to load connected AI apps.',
        );
      }
    } finally {
      if (mountedRef.current && seq === loadSeqRef.current) {
        setLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    if (!open) {
      activeAbortRef.current?.abort();
      activeAbortRef.current = null;
      loadSeqRef.current += 1;
      revokeSeqRef.current += 1;
      clearCopyTimers();
      setApps([]);
      setCopyState('idle');
      setAnnouncement('');
      setRevokeTarget(null);
      setRevoking(false);
      setRevokeError(null);
      setLoadError('');
      setLoading(false);
      return;
    }
    void fetchApps();
  }, [open, fetchApps, clearCopyTimers]);

  const reportCopy = (ok: boolean) => {
    clearCopyTimers();
    let msg = ok ? 'Copied!' : 'Copy failed';
    if (msg === lastCopyAnnouncement) {
      msg += '\u00A0';
    }
    lastCopyAnnouncement = msg;
    setCopyState(ok ? 'copied' : 'failed');
    setAnnouncement('');
    copyRafRef.current = window.requestAnimationFrame(() => {
      copyRafRef.current = null;
      if (mountedRef.current) {
        setAnnouncement(msg);
      }
    });
    copyTimerRef.current = window.setTimeout(() => {
      copyTimerRef.current = null;
      if (mountedRef.current) {
        setCopyState('idle');
        setAnnouncement('');
      }
    }, 2500);
  };

  const handleCopy = async () => {
    const targetValue = urlInputRef.current?.value ?? mcpUrl;
    if (!targetValue) {
      return;
    }
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(targetValue);
        reportCopy(true);
        return;
      }
      reportCopy(legacyCopy(targetValue));
    } catch {
      reportCopy(legacyCopy(targetValue));
    }
  };

  const handleConfirmRevoke = async () => {
    if (!revokeTarget || revoking) {
      return;
    }
    const targetId = revokeTarget.id;
    const seq = ++revokeSeqRef.current;
    setRevoking(true);
    setRevokeError(null);
    try {
      await api.revokeOAuthApp(targetId);
      if (!mountedRef.current || seq !== revokeSeqRef.current) {
        return;
      }
      setRevokeTarget(null);
      setApps((prev) => prev.filter((item) => item.id !== targetId));
      void fetchApps();
    } catch (err) {
      if (mountedRef.current && seq === revokeSeqRef.current) {
        setRevokeError(
          err instanceof Error ? err.message : 'Failed to revoke access. Please try again.',
        );
      }
    } finally {
      if (mountedRef.current && seq === revokeSeqRef.current) {
        setRevoking(false);
      }
    }
  };

  const copyLabel =
    copyState === 'copied'
      ? 'Copied!'
      : copyState === 'failed'
        ? 'Copy failed'
        : 'Copy';

  return (
    <>
      <ModalDialog
        open={open}
        onClose={onClose}
        title="Connected AI Apps"
        subtitle="Link Gemini or other AI assistants to your SplitLedger account."
        wide
      >
        <div className="form-stack connected-apps-dialog">
          <section className="connected-apps-section" aria-labelledby={connectHeadingId}>
            <div className="connected-apps-section-head">
              <h2 id={connectHeadingId} className="connected-apps-heading">
                Connect Gemini
              </h2>
            </div>

            {mcpUrl ? (
              <div className="field">
                <label htmlFor={mcpUrlInputId}>SplitLedger MCP URL</label>
                <div className="invite-link-row">
                  <input
                    ref={urlInputRef}
                    id={mcpUrlInputId}
                    type="text"
                    className="input mono"
                    readOnly
                    value={mcpUrl}
                    aria-label="SplitLedger MCP URL"
                    onFocus={(e) => e.currentTarget.select()}
                  />
                  <span className="copy-wrap">
                    <button
                      type="button"
                      className="btn btn-primary copy-button"
                      data-copied={copyState === 'copied' ? '' : undefined}
                      data-failed={copyState === 'failed' ? '' : undefined}
                      onClick={() => void handleCopy()}
                    >
                      {copyLabel}
                    </button>
                    <span className="visually-hidden" role="status">
                      {announcement}
                    </span>
                  </span>
                </div>
                {copyState === 'failed' && (
                  <p className="hint connected-apps-copy-fallback" role="alert">
                    Clipboard access was blocked. Select the URL above and copy it manually.
                  </p>
                )}
              </div>
            ) : (
              <p className="hint" style={{ margin: 0 }}>
                MCP endpoint URL is not configured on this server. Set <code>PUBLIC_URL</code> to display the link.
              </p>
            )}

            <ol className="connected-apps-steps">
              <li>
                Open <strong>gemini.google.com</strong> and navigate to <strong>Connectors</strong>.
              </li>
              <li>
                Click <strong>+ Custom</strong> and paste your SplitLedger MCP URL above.
              </li>
              <li>
                Select <strong>Sign in with Google</strong> and approve the requested permissions.
              </li>
            </ol>
          </section>

          <hr className="connected-apps-divider" aria-hidden="true" />

          <section className="connected-apps-section" aria-labelledby={activeHeadingId}>
            <div className="connected-apps-section-head">
              <h2 id={activeHeadingId} className="connected-apps-heading">
                Active apps
              </h2>
              {!loading && !loadError && apps.length > 0 && (
                <span className="badge">{apps.length}</span>
              )}
            </div>

            {loadError && (
              <div className="connected-apps-error">
                <div className="alert alert-danger" role="alert" style={{ margin: 0 }}>
                  {loadError}
                </div>
                <div>
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => void fetchApps()}
                  >
                    Retry
                  </button>
                </div>
              </div>
            )}

            {loading ? (
              <p className="muted" style={{ margin: 0 }}>
                Loading connected apps…
              </p>
            ) : !loadError && apps.length === 0 ? (
              <div className="connected-apps-empty">
                <p className="muted" style={{ margin: 0 }}>
                  No AI apps are connected to your account yet. Use the MCP URL above to connect Gemini.
                </p>
              </div>
            ) : !loadError && apps.length > 0 ? (
              <ul className="connected-apps-list">
                {apps.map((app) => {
                  const readWrite = hasWriteScope(app.scope);
                  return (
                    <li key={app.id} className="connected-app-card">
                      <div className="connected-app-head">
                        <span className="connected-app-name">{app.client_name}</span>
                        <span className={`badge ${readWrite ? 'badge-accent' : 'badge-ok'}`}>
                          {readWrite ? 'Read & Write' : 'Read'}
                        </span>
                      </div>
                      <div className="connected-app-footer">
                        <dl className="connected-app-meta">
                          <div className="connected-app-meta-item">
                            <dt>Connected</dt>
                            <dd>{formatEventDateWithYear(app.created_at)}</dd>
                          </div>
                          <div className="connected-app-meta-item">
                            <dt>Last used</dt>
                            <dd>
                              {app.last_used_at
                                ? formatEventDateWithYear(app.last_used_at)
                                : 'Never'}
                            </dd>
                          </div>
                          <div className="connected-app-meta-item">
                            <dt>Expires</dt>
                            <dd>{formatEventDateWithYear(app.refresh_expires_at)}</dd>
                          </div>
                        </dl>
                        <button
                          type="button"
                          className="btn btn-sm btn-danger connected-app-revoke-btn"
                          onClick={() => {
                            setRevokeError(null);
                            setRevokeTarget(app);
                          }}
                        >
                          Revoke
                          <span className="visually-hidden"> {app.client_name}</span>
                        </button>
                      </div>
                    </li>
                  );
                })}
              </ul>
            ) : null}
          </section>

          <div className="form-actions">
            <button type="button" className="btn" onClick={onClose}>
              Done
            </button>
          </div>
        </div>
      </ModalDialog>

      <ConfirmDialog
        open={open && revokeTarget !== null}
        title="Revoke connected app?"
        description={
          revokeTarget ? (
            <>
              Immediately revoke access for <strong>{revokeTarget.client_name}</strong>? Any active
              sessions in that app will stop working right away and will need to reconnect.
            </>
          ) : (
            ''
          )
        }
        confirmLabel="Revoke access"
        confirmVariant="danger"
        cancelLabel="Cancel"
        busy={revoking}
        busyLabel="Revoking…"
        error={revokeError}
        onCancel={() => {
          setRevokeError(null);
          setRevokeTarget(null);
        }}
        onConfirm={handleConfirmRevoke}
      />
    </>
  );
}
