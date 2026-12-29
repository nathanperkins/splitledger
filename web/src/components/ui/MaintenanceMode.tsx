import { useEffect, useId, useState, type FormEvent, type ReactNode } from 'react';
import { api, type MaintenanceState } from '../../api/client';
import { DiscardChangesDialog } from './ConfirmDialog';
import { ModalDialog } from './ModalDialog';

const DURATION_PRESETS = [
  { label: '15m', minutes: 15 },
  { label: '30m', minutes: 30 },
  { label: '1h', minutes: 60 },
  { label: '2h', minutes: 120 },
  { label: '4h', minutes: 240 },
] as const;

const MIN_DURATION_MINUTES = 1;
const MAX_DURATION_MINUTES = 10080;
const MAX_MESSAGE_LENGTH = 500;

export function formatMaintenanceTimestamp(rfc3339?: string | null): string | null {
  if (!rfc3339) {
    return null;
  }
  const ms = Date.parse(rfc3339);
  if (Number.isNaN(ms)) {
    return rfc3339;
  }
  try {
    return new Intl.DateTimeFormat(undefined, {
      dateStyle: 'medium',
      timeStyle: 'short',
      timeZoneName: 'short',
    }).format(new Date(ms));
  } catch {
    return new Date(ms).toLocaleString();
  }
}

export function formatDurationMinutes(minutes?: number | null): string | null {
  if (typeof minutes !== 'number' || !Number.isFinite(minutes) || minutes <= 0) {
    return null;
  }
  const rounded = Math.round(minutes);
  const days = Math.floor(rounded / 1440);
  const remAfterDays = rounded % 1440;
  const hours = Math.floor(remAfterDays / 60);
  const mins = remAfterDays % 60;

  const durationObj: { days?: number; hours?: number; minutes?: number } = {};
  if (days > 0) durationObj.days = days;
  if (hours > 0) durationObj.hours = hours;
  if (mins > 0 || (days === 0 && hours === 0)) durationObj.minutes = mins;

  try {
    const DurationFormatCtor = (
      Intl as unknown as {
        DurationFormat?: new (
          locale: string | undefined,
          opts: { style: 'long' | 'short' | 'narrow' },
        ) => { format: (value: typeof durationObj) => string };
      }
    ).DurationFormat;
    if (typeof DurationFormatCtor === 'function') {
      return new DurationFormatCtor(undefined, {
        style: days > 0 || (hours > 0 && mins > 0) ? 'short' : 'long',
      }).format(durationObj);
    }
  } catch {
    // Fallback below.
  }

  const parts: string[] = [];
  if (days > 0) parts.push(`${days}d`);
  if (hours > 0) parts.push(`${hours}h`);
  if (mins > 0 || parts.length === 0) {
    parts.push(days === 0 && hours === 0 ? `${mins} minute${mins === 1 ? '' : 's'}` : `${mins}m`);
  }
  return parts.join(' ');
}

export function getEtaStatus(
  eta?: string | null,
  nowMs: number = Date.now(),
): { text: string; pastDue: boolean } | null {
  if (!eta) {
    return null;
  }
  const etaMs = Date.parse(eta);
  if (Number.isNaN(etaMs)) {
    return null;
  }
  const diffMs = etaMs - nowMs;
  if (diffMs <= 0) {
    return { text: 'Wrapping up shortly', pastDue: true };
  }
  const remainingMinutes = Math.max(1, Math.ceil(diffMs / 60_000));
  const label = formatDurationMinutes(remainingMinutes);
  return {
    text: label ? `About ${label} remaining` : 'Back shortly',
    pastDue: false,
  };
}

function computePreviewEta(startedAt: string | null | undefined, minutes: number): string | null {
  if (!Number.isInteger(minutes) || minutes < MIN_DURATION_MINUTES || minutes > MAX_DURATION_MINUTES) {
    return null;
  }
  const baseMs = startedAt ? Date.parse(startedAt) : Date.now();
  if (Number.isNaN(baseMs)) {
    return null;
  }
  return formatMaintenanceTimestamp(new Date(baseMs + minutes * 60_000).toISOString());
}

export function MaintenanceSplash({
  maintenance,
  isSignedIn,
  userName,
  checking,
  checkFeedback,
  authError,
  onCheckAgain,
  onLogout,
  signInControls,
}: {
  maintenance: MaintenanceState;
  isSignedIn: boolean;
  userName?: string;
  checking: boolean;
  checkFeedback?: string;
  authError?: string;
  onCheckAgain: () => void;
  onLogout?: () => void;
  signInControls?: ReactNode;
}) {
  const [showAdminSignIn, setShowAdminSignIn] = useState(false);
  const [nowMs, setNowMs] = useState(() => Date.now());

  useEffect(() => {
    const id = window.setInterval(() => setNowMs(Date.now()), 30_000);
    return () => window.clearInterval(id);
  }, []);

  const startedLabel = formatMaintenanceTimestamp(maintenance.started_at);
  const durationLabel = formatDurationMinutes(maintenance.expected_duration_minutes);
  const etaLabel = formatMaintenanceTimestamp(maintenance.eta);
  const etaStatus = getEtaStatus(maintenance.eta, nowMs);

  return (
    <main className="auth-shell">
      <article className="card auth-card maintenance-splash-card" aria-labelledby="maintenance-heading">
        <div className="brand-link">
          <img className="brand-mark" src="/icon.svg" alt="" width={32} height={32} />
          <div>
            <p className="brand-title">SplitLedger</p>
            <p className="brand-subtitle">Shared expenses &amp; settle-up</p>
          </div>
        </div>

        <div className="maintenance-badge-row">
          <span className="maintenance-badge">Maintenance mode</span>
        </div>

        <div className="stack-sm">
          <h1 id="maintenance-heading" className="maintenance-title">
            We&rsquo;ll be right back
          </h1>
          <p className="maintenance-note">
            {maintenance.message ||
              'SplitLedger is temporarily offline for scheduled maintenance. Your ledger data is safe.'}
          </p>
        </div>

        {authError && (
          <div className="alert alert-danger" role="alert">
            {authError}
          </div>
        )}

        {(startedLabel || durationLabel || etaLabel) && (
          <dl className="maintenance-meta-grid">
            {startedLabel && (
              <div className="maintenance-meta-item">
                <dt>Started</dt>
                <dd>
                  <time dateTime={maintenance.started_at ?? undefined}>{startedLabel}</time>
                </dd>
              </div>
            )}
            {durationLabel && (
              <div className="maintenance-meta-item">
                <dt>Expected duration</dt>
                <dd>{durationLabel}</dd>
              </div>
            )}
            {etaLabel && (
              <div className="maintenance-meta-item maintenance-meta-wide">
                <dt>Estimated completion</dt>
                <dd>
                  <time dateTime={maintenance.eta ?? undefined}>{etaLabel}</time>
                  {etaStatus && (
                    <span
                      className={`maintenance-eta-status${etaStatus.pastDue ? ' is-past-due' : ''}`}
                    >
                      {etaStatus.text}
                    </span>
                  )}
                </dd>
              </div>
            )}
          </dl>
        )}

        {checkFeedback && (
          <p className="hint maintenance-feedback" role="status" aria-live="polite">
            {checkFeedback}
          </p>
        )}

        <div className="maintenance-actions">
          <button
            type="button"
            className="btn btn-primary"
            disabled={checking}
            onClick={onCheckAgain}
          >
            {checking ? 'Checking…' : 'Check again'}
          </button>

          {isSignedIn ? (
            <button type="button" className="btn maintenance-signout-btn" onClick={onLogout}>
              Sign out{userName ? ` (${userName})` : ''}
            </button>
          ) : (
            signInControls && (
              <button
                type="button"
                className="btn btn-ghost"
                aria-expanded={showAdminSignIn}
                onClick={() => setShowAdminSignIn((v) => !v)}
              >
                {showAdminSignIn ? 'Hide admin sign in' : 'Admin sign in'}
              </button>
            )
          )}
        </div>

        {!isSignedIn && showAdminSignIn && signInControls && (
          <div className="maintenance-admin-signin">
            <p className="hint" style={{ margin: 0 }}>
              Admins can sign in during maintenance to manage the outage or turn it off.
            </p>
            {signInControls}
          </div>
        )}
      </article>
    </main>
  );
}

export function MaintenanceAdminBanner({
  maintenance,
  busy,
  error,
  isStatic = false,
  onEdit,
  onTurnOff,
}: {
  maintenance: MaintenanceState;
  busy: boolean;
  error?: string;
  isStatic?: boolean;
  onEdit: () => void;
  onTurnOff: () => void;
}) {
  const [nowMs, setNowMs] = useState(() => Date.now());

  useEffect(() => {
    const id = window.setInterval(() => setNowMs(Date.now()), 30_000);
    return () => window.clearInterval(id);
  }, []);

  const startedLabel = formatMaintenanceTimestamp(maintenance.started_at);
  const durationLabel = formatDurationMinutes(maintenance.expected_duration_minutes);
  const etaLabel = formatMaintenanceTimestamp(maintenance.eta);
  const etaStatus = getEtaStatus(maintenance.eta, nowMs);

  return (
    <section
      className={`maintenance-admin-banner${isStatic ? ' is-static' : ''}`}
      aria-label="Maintenance mode active"
    >
      <div className="maintenance-banner-body">
        <div className="maintenance-banner-heading">
          <span className="maintenance-banner-dot" aria-hidden="true" />
          <strong>Maintenance mode is ON</strong>
          <span className="maintenance-banner-sub">Non-admin users are blocked</span>
        </div>

        {maintenance.message && (
          <p className="maintenance-banner-note">{maintenance.message}</p>
        )}

        <div className="maintenance-banner-meta">
          {startedLabel && (
            <span>
              Started: <time dateTime={maintenance.started_at ?? undefined}>{startedLabel}</time>
            </span>
          )}
          {durationLabel && <span>Duration: {durationLabel}</span>}
          {etaLabel && (
            <span>
              ETA: <time dateTime={maintenance.eta ?? undefined}>{etaLabel}</time>
              {etaStatus && (
                <>
                  {' '}
                  <em>({etaStatus.text})</em>
                </>
              )}
            </span>
          )}
        </div>

        {error && (
          <div className="alert alert-danger" role="alert" style={{ marginTop: '0.5rem' }}>
            {error}
          </div>
        )}
      </div>

      <div className="maintenance-banner-actions">
        <button type="button" className="btn btn-sm" disabled={busy} onClick={onEdit}>
          Edit
        </button>
        <button
          type="button"
          className="btn btn-sm btn-danger"
          disabled={busy}
          onClick={onTurnOff}
        >
          {busy ? 'Turning off…' : 'Turn off'}
        </button>
      </div>
    </section>
  );
}

export function MaintenanceControlDialog({
  open,
  maintenance,
  onClose,
  onUpdated,
}: {
  open: boolean;
  maintenance: MaintenanceState | null;
  onClose: () => void;
  onUpdated: (next: MaintenanceState) => void;
}) {
  const [busy, setBusy] = useState(false);
  const [isDirty, setIsDirty] = useState(false);
  const [confirmDiscardOpen, setConfirmDiscardOpen] = useState(false);

  useEffect(() => {
    if (!open) {
      setIsDirty(false);
      setConfirmDiscardOpen(false);
    }
  }, [open, maintenance?.enabled]);

  const requestClose = () => {
    if (busy) {
      return;
    }
    if (isDirty) {
      setConfirmDiscardOpen(true);
      return;
    }
    onClose();
  };

  return (
    <>
      <ModalDialog
        open={open}
        dirty={isDirty}
        onCloseRequest={requestClose}
        onClose={() => {
          if (!busy) {
            setIsDirty(false);
            setConfirmDiscardOpen(false);
            onClose();
          }
        }}
        disableClose={busy}
        title={maintenance?.enabled ? 'Manage Maintenance Mode' : 'Turn On Maintenance Mode'}
        subtitle={
          maintenance?.enabled
            ? 'Update the notice or ETA without resetting the start time, or turn maintenance mode off.'
            : 'Temporarily block non-admin users from reading or writing ledger data.'
        }
      >
        <MaintenanceControlForm
          key={open ? (maintenance?.enabled ? 'open-on' : 'open-off') : 'closed'}
          maintenance={maintenance}
          onBusyChange={setBusy}
          onDirtyChange={setIsDirty}
          onCancel={requestClose}
          onUpdated={(next) => {
            setIsDirty(false);
            setConfirmDiscardOpen(false);
            onUpdated(next);
          }}
        />
      </ModalDialog>
      <DiscardChangesDialog
        open={open && confirmDiscardOpen}
        onKeepEditing={() => setConfirmDiscardOpen(false)}
        onDiscard={() => {
          setConfirmDiscardOpen(false);
          setIsDirty(false);
          onClose();
        }}
      />
    </>
  );
}

function MaintenanceControlForm({
  maintenance,
  onBusyChange,
  onDirtyChange,
  onCancel,
  onUpdated,
}: {
  maintenance: MaintenanceState | null;
  onBusyChange: (busy: boolean) => void;
  onDirtyChange: (dirty: boolean) => void;
  onCancel: () => void;
  onUpdated: (next: MaintenanceState) => void;
}) {
  const isEnabled = Boolean(maintenance?.enabled);
  const initialDurationStr = maintenance?.expected_duration_minutes
    ? String(maintenance.expected_duration_minutes)
    : '30';
  const initialMessage = maintenance?.message ?? '';
  const [durationStr, setDurationStr] = useState(initialDurationStr);
  const [message, setMessage] = useState(initialMessage);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  const isDirty = durationStr !== initialDurationStr || message !== initialMessage;

  useEffect(() => {
    onDirtyChange(isDirty);
  }, [isDirty, onDirtyChange]);

  useEffect(() => {
    return () => onDirtyChange(false);
  }, [onDirtyChange]);

  useEffect(() => {
    onBusyChange(busy);
  }, [busy, onBusyChange]);

  useEffect(() => {
    return () => onBusyChange(false);
  }, [onBusyChange]);

  const durationId = useId();
  const durationHintId = useId();
  const messageId = useId();
  const messageHintId = useId();

  const parsedDuration = Number(durationStr);
  const previewEta = computePreviewEta(
    isEnabled ? maintenance?.started_at : null,
    parsedDuration,
  );
  const startedLabel = isEnabled ? formatMaintenanceTimestamp(maintenance?.started_at) : null;

  const handleSave = async (e: FormEvent) => {
    e.preventDefault();
    if (busy) {
      return;
    }
    setError('');
    if (
      !Number.isInteger(parsedDuration) ||
      parsedDuration < MIN_DURATION_MINUTES ||
      parsedDuration > MAX_DURATION_MINUTES
    ) {
      setError(`Expected duration must be a whole number between ${MIN_DURATION_MINUTES} and ${MAX_DURATION_MINUTES} minutes.`);
      return;
    }
    const trimmedMsg = message.trim();
    if (trimmedMsg.length > MAX_MESSAGE_LENGTH) {
      setError(`Notice message must be ${MAX_MESSAGE_LENGTH} characters or fewer.`);
      return;
    }

    setBusy(true);
    try {
      const next = await api.updateMaintenanceStatus({
        enabled: true,
        expected_duration_minutes: parsedDuration,
        message: trimmedMsg,
      });
      onUpdated(next);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to update maintenance mode.');
    } finally {
      setBusy(false);
    }
  };

  const handleTurnOff = async () => {
    if (busy) {
      return;
    }
    setError('');
    setBusy(true);
    try {
      const next = await api.updateMaintenanceStatus({ enabled: false });
      onUpdated(next);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to turn off maintenance mode.');
    } finally {
      setBusy(false);
    }
  };

  return (
    <form className="form-stack" onSubmit={handleSave}>
      {error && (
        <div className="alert alert-danger" role="alert">
          {error}
        </div>
      )}

      {isEnabled && startedLabel && (
        <div className="alert alert-warn">
          <strong>Active since {startedLabel}.</strong> Editing duration or message keeps this
          start time and recalculates the ETA.
        </div>
      )}

      <div className="field">
        <label htmlFor={durationId}>Expected duration (minutes)</label>
        <div className="maintenance-presets" role="group" aria-label="Duration presets">
          {DURATION_PRESETS.map((preset) => (
            <button
              key={preset.minutes}
              type="button"
              className="chip"
              aria-pressed={parsedDuration === preset.minutes}
              disabled={busy}
              onClick={() => setDurationStr(String(preset.minutes))}
            >
              {preset.label}
            </button>
          ))}
        </div>
        <input
          id={durationId}
          type="number"
          className="input mono"
          min={MIN_DURATION_MINUTES}
          max={MAX_DURATION_MINUTES}
          step={1}
          required
          data-initial-focus="true"
          aria-describedby={durationHintId}
          disabled={busy}
          value={durationStr}
          onChange={(e) => setDurationStr(e.target.value)}
        />
        <span id={durationHintId} className="hint">
          {previewEta
            ? `Estimated completion: ${previewEta} (local time)`
            : 'Enter a duration between 1 and 10,080 minutes (7 days).'}
        </span>
      </div>

      <div className="field">
        <div className="flex-between">
          <label htmlFor={messageId}>Notice message</label>
          <span className="hint mono">
            {message.length}/{MAX_MESSAGE_LENGTH}
          </span>
        </div>
        <textarea
          id={messageId}
          className="input"
          rows={3}
          maxLength={MAX_MESSAGE_LENGTH}
          placeholder="e.g. Upgrading the database — we'll be back shortly."
          aria-describedby={messageHintId}
          disabled={busy}
          value={message}
          onChange={(e) => setMessage(e.target.value)}
        />
        <span id={messageHintId} className="hint">
          Optional note shown to users on the maintenance screen.
        </span>
      </div>

      <div className="flex-between" style={{ paddingTop: '0.5rem', borderTop: '1px solid var(--color-border)' }}>
        {isEnabled ? (
          <button
            type="button"
            className="btn btn-danger btn-sm"
            disabled={busy}
            onClick={() => void handleTurnOff()}
          >
            {busy ? 'Working…' : 'Turn Off'}
          </button>
        ) : (
          <span />
        )}
        <div className="flex-wrap">
          <button type="button" className="btn" disabled={busy} onClick={onCancel}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary" disabled={busy}>
            {busy
              ? 'Saving…'
              : isEnabled
                ? 'Save Changes'
                : 'Turn On Maintenance'}
          </button>
        </div>
      </div>
    </form>
  );
}
