import { useEffect, useRef, useState } from 'react';
import { api, ApiError, type GroupDetailDTO, type InvitePreviewDTO } from '../api/client';
import { formatEventDateWithYear } from '../lib/dates';

export function InviteAcceptView({
  token,
  userName,
  onJoined,
  onGoHome,
  onLogout,
}: {
  token: string;
  userName: string;
  onJoined: (group: GroupDetailDTO) => void;
  onGoHome: () => void;
  onLogout: () => void;
}) {
  const [preview, setPreview] = useState<InvitePreviewDTO | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [joining, setJoining] = useState(false);
  const mountedRef = useRef(true);
  const joiningRef = useRef(false);
  const refreshAbortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    mountedRef.current = true;
    const controller = new AbortController();
    setLoading(true);
    setError('');
    setPreview(null);
    api
      .getInvite(token, controller.signal)
      .then((res) => {
        if (mountedRef.current && !controller.signal.aborted) {
          setPreview(res);
          setLoading(false);
        }
      })
      .catch((err) => {
        if (!mountedRef.current || controller.signal.aborted) {
          return;
        }
        if (err instanceof ApiError && err.status === 404) {
          setError('Invite link not found. Ask your partner to generate a fresh link.');
        } else {
          setError(err instanceof Error ? err.message : 'Failed to load invite link.');
        }
        setLoading(false);
      });
    return () => {
      mountedRef.current = false;
      controller.abort();
      refreshAbortRef.current?.abort();
    };
  }, [token]);

  const handleJoin = async () => {
    if (joiningRef.current) {
      return;
    }
    joiningRef.current = true;
    setError('');
    setJoining(true);
    try {
      const res = await api.acceptInvite(token);
      if (mountedRef.current) {
        onJoined(res.group);
      }
    } catch (err) {
      if (!mountedRef.current) {
        return;
      }
      setError(err instanceof Error ? err.message : 'Failed to join group.');
      refreshAbortRef.current?.abort();
      const refreshController = new AbortController();
      refreshAbortRef.current = refreshController;
      try {
        const refreshed = await api.getInvite(token, refreshController.signal);
        if (mountedRef.current && !refreshController.signal.aborted) {
          setPreview(refreshed);
        }
      } catch {
        // Keep the primary accept error visible.
      }
    } finally {
      joiningRef.current = false;
      if (mountedRef.current) {
        setJoining(false);
      }
    }
  };

  return (
    <main className="auth-shell">
      <article className="card auth-card stack-md">
        <div className="brand-link">
          <img className="brand-mark" src="/icon.svg" alt="" width={32} height={32} />
          <div>
            <h1 className="brand-title">Group Invite</h1>
            <p className="brand-subtitle">SplitLedger shared ledger</p>
          </div>
        </div>

        <div className="invite-account-bar">
          <span className="muted" style={{ fontSize: '0.82rem' }}>
            Signed in as <strong>{userName}</strong>
          </span>
          <button
            type="button"
            className="btn btn-sm"
            disabled={joining}
            onClick={onLogout}
          >
            Sign Out
          </button>
        </div>

        {loading ? (
          <p className="muted" style={{ margin: 0 }}>
            Checking invite link…
          </p>
        ) : (
          <>
            {error && (
              <div className="alert alert-danger" role="alert">
                {error}
              </div>
            )}

            {preview && (
              <div className="stack-sm">
                <div className="invite-preview-box">
                  <div className="invite-preview-title">
                    {preview.group_icon ? `${preview.group_icon} ` : ''}
                    {preview.group_name}
                  </div>
                  <p className="muted" style={{ margin: 0, fontSize: '0.9rem' }}>
                    Invited by <strong>{preview.invited_by_name}</strong> · Expires{' '}
                    {formatEventDateWithYear(preview.expires_at)}
                  </p>
                </div>

                {preview.status === 'used' ? (
                  <div className="stack-sm">
                    <span className="badge badge-warn">Already used</span>
                    <p className="muted" style={{ margin: 0, fontSize: '0.9rem' }}>
                      This invite link has already been used and cannot be redeemed again.
                    </p>
                    <div className="form-actions">
                      <button type="button" className="btn" onClick={onGoHome}>
                        Go to Ledger
                      </button>
                    </div>
                  </div>
                ) : preview.status === 'expired' ? (
                  <div className="stack-sm">
                    <span className="badge badge-danger">Expired</span>
                    <p className="muted" style={{ margin: 0, fontSize: '0.9rem' }}>
                      This invite link has expired. Ask a group member to create a new link.
                    </p>
                    <div className="form-actions">
                      <button type="button" className="btn" onClick={onGoHome}>
                        Go to Ledger
                      </button>
                    </div>
                  </div>
                ) : preview.status === 'revoked' ? (
                  <div className="stack-sm">
                    <span className="badge badge-danger">Revoked</span>
                    <p className="muted" style={{ margin: 0, fontSize: '0.9rem' }}>
                      This invite link has been revoked. Ask a group member to create a new link.
                    </p>
                    <div className="form-actions">
                      <button type="button" className="btn" onClick={onGoHome}>
                        Go to Ledger
                      </button>
                    </div>
                  </div>
                ) : preview.already_member ? (
                  <div className="stack-sm">
                    <span className="badge badge-ok">Already a member</span>
                    <p className="muted" style={{ margin: 0, fontSize: '0.9rem' }}>
                      You&apos;re already in {preview.group_name}. This single-use invite was not
                      consumed so your partner can still use it.
                    </p>
                    <div className="form-actions">
                      <button type="button" className="btn btn-primary" onClick={onGoHome}>
                        Go to Ledger
                      </button>
                    </div>
                  </div>
                ) : (
                  <div className="stack-sm">
                    <p style={{ margin: 0, fontSize: '0.9rem' }}>
                      Join <strong>{preview.group_name}</strong> to share expenses and track your
                      settlement line. This invite link can only be used once.
                    </p>
                    <div className="form-actions">
                      <button type="button" className="btn" disabled={joining} onClick={onGoHome}>
                        Cancel
                      </button>
                      <button
                        type="button"
                        className="btn btn-primary"
                        disabled={joining}
                        onClick={() => void handleJoin()}
                      >
                        {joining ? 'Joining…' : 'Join Group'}
                      </button>
                    </div>
                  </div>
                )}
              </div>
            )}

            {!preview && (
              <div className="form-actions">
                <button type="button" className="btn" onClick={onGoHome}>
                  Go to Ledger
                </button>
              </div>
            )}
          </>
        )}
      </article>
    </main>
  );
}
